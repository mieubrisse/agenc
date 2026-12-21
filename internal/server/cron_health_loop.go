package server

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mieubrisse/stacktrace"

	"github.com/odyssey/agenc/internal/config"
	"github.com/odyssey/agenc/internal/cronhealth"
	"github.com/odyssey/agenc/internal/database"
	"github.com/odyssey/agenc/internal/launchd"
)

const (
	// cronHealthCheckInterval is how often the monitor re-derives which crons
	// have gone quiet. Each cycle is a cached config read, one missions query
	// and one small state query, so a short interval costs almost nothing and
	// keeps the notice close behind the event.
	cronHealthCheckInterval = 1 * time.Minute

	// cronHealthStartupDelay keeps the monitor from judging during the first
	// moments after the server comes up. A machine waking from sleep or booting
	// starts the server and replays launchd's deferred cron fires at roughly
	// the same time; without this the monitor could read the seconds before
	// those runs land as silence.
	cronHealthStartupDelay = 3 * time.Minute

	// cronQuietNotificationKind tags the notification this monitor posts.
	cronQuietNotificationKind = "cron.quiet"

	// cronMissedNotificationKind tags the notification posted when a single
	// scheduled firing never launched.
	cronMissedNotificationKind = "cron.missed"

	// cronMissedFireGrace is how long after a scheduled fire time a launch may
	// still arrive before the firing is called missed. Generous because a
	// launch is recorded only once the mission exists, and nothing is lost by
	// mentioning a missed firing half an hour late.
	cronMissedFireGrace = 30 * time.Minute

	// cronWakeGapThreshold is how long a gap between two monitor cycles must be
	// before it is read as the machine having slept. The ticker runs every
	// minute, so a gap this size means the process was not running.
	cronWakeGapThreshold = 5 * cronHealthCheckInterval

	// CronMissionSource is the missions.source value the cron scheduler writes.
	// Missions carrying it are how a cron proves it ran. Exported so the
	// wrapper in cmd can recognise a cron mission.
	CronMissionSource = "cron"
)

// cronHealthStartupDelayForEnvironment returns how long to wait before the
// first pass.
//
// The delay exists to let launchd replay the cron fires it deferred while the
// machine slept, so that the monitor does not read the seconds between "machine
// woke up" and "those runs landed" as silence. The test environment never
// registers plists, so there is no launchd to wait for and no reason to wait.
func cronHealthStartupDelayForEnvironment() time.Duration {
	if config.IsTestEnv() {
		return 0
	}
	return cronHealthStartupDelay
}

// monitoredCron pairs a cron's judgeable state with the identity and memory the
// monitor needs in order to act on the judgment.
type monitoredCron struct {
	cronID string
	state  cronhealth.CronState
	// hasBeenReportedQuiet is true when the user has already been told about
	// this cron's current quiet spell, which is what keeps a cron broken for a
	// month to one note rather than thirty.
	hasBeenReportedQuiet bool
	// lastLaunchAt is the most recent scheduled launch known for this cron,
	// from the monitor's own record or a mission, whichever is later.
	lastLaunchAt *time.Time
	// missedFireCheckedThrough is the latest scheduled fire time already
	// judged for a missed firing. Nil until the monitor starts watching.
	missedFireCheckedThrough *time.Time
}

// missedFiring is one scheduled fire time that passed with no launch recorded.
type missedFiring struct {
	cronName           string
	scheduleExpression string
	dueAt              time.Time
}

// runCronHealthLoop periodically checks whether every enabled cron is still
// producing missions, and posts one informational notification naming the crons
// that have gone quiet.
//
// This exists because a cron that stops running emits no signal of its own. In
// the failure it was built for, launchd fired each job on time and the spawn
// aborted before agenc executed, so there was no error anywhere to catch — only
// an absence, which nothing was comparing the schedule against.
func (s *Server) runCronHealthLoop(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(cronHealthStartupDelayForEnvironment()):
		s.runCronHealthCycle(time.Now())
	}

	ticker := time.NewTicker(cronHealthCheckInterval)
	defer ticker.Stop()

	lastCycleAt := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			now := time.Now()
			// Wall-clock difference (Round(0) drops the monotonic reading,
			// which does not advance while a Mac sleeps). A long gap means the
			// machine just woke, and launchd is about to replay the cron fires
			// it deferred; judging a missed firing before they land would
			// report runs that are seconds from starting.
			if now.Round(0).Sub(lastCycleAt.Round(0)) > cronWakeGapThreshold {
				s.cronMissedFireSettleUntil = now.Add(cronHealthStartupDelay)
			}
			lastCycleAt = now
			s.runCronHealthCycle(now)
		}
	}
}

// runCronHealthCycle performs one pass: gather, judge, notify about crons that
// have newly gone quiet, and forget the ones that have started running again.
func (s *Server) runCronHealthCycle(now time.Time) {
	monitored, err := s.gatherMonitoredCrons(now)
	if err != nil {
		s.logger.Printf("Cron health: skipping this cycle, failed to read cron state: %v", err)
		return
	}

	quietCronNames := indexFindingsByCronName(cronhealth.Evaluate(collectCronStates(monitored), now))

	newlyQuiet := []cronhealth.Finding{}
	for _, cron := range monitored {
		finding, isQuiet := quietCronNames[cron.state.Name]

		if isQuiet && !cron.hasBeenReportedQuiet {
			newlyQuiet = append(newlyQuiet, finding)
			continue
		}

		if !isQuiet && cron.hasBeenReportedQuiet {
			s.logger.Printf("Cron health: '%v' is producing missions again", cron.state.Name)
			if err := s.db.SetCronQuietNotifiedAt(cron.cronID, nil); err != nil {
				s.logger.Printf("Cron health: failed to clear the quiet notice for '%v': %v", cron.state.Name, err)
			}
		}
	}

	if len(newlyQuiet) > 0 {
		s.reportQuietCrons(newlyQuiet, monitored, now)
	}

	if now.Before(s.cronMissedFireSettleUntil) {
		return
	}
	s.checkMissedFirings(monitored, quietCronNames, now)
}

// checkMissedFirings reports, once each, the scheduled firings that passed
// with no launch recorded.
//
// The quiet check above needs two of a cron's own cycles to pass before it
// speaks, which for a monthly cron is two months. This check asks the narrower
// question of every single firing: the schedule said this cron should have
// launched at a given minute, the grace period has passed, and no launch at or
// after that minute is on record. Each fire time is judged exactly once, which
// the missed_fire_checked_through checkpoint enforces across cycles and
// restarts, so a firing skipped while the server was stopped is still reported
// when it comes back.
//
// A cron already reported quiet is left to that note: a cron that is dead
// rather than unlucky would otherwise earn one notification per firing.
func (s *Server) checkMissedFirings(monitored []monitoredCron, quietCronNames map[string]cronhealth.Finding, now time.Time) {
	missed := []missedFiring{}
	for _, cron := range monitored {
		// Start watching from now, so fires from before the monitor kept its
		// own launch record are never judged against a record that is missing.
		if cron.missedFireCheckedThrough == nil {
			if err := s.db.SetCronMissedFireCheckedThrough(cron.cronID, now); err != nil {
				s.logger.Printf("Cron health: failed to start watching firings of '%v': %v", cron.state.Name, err)
			}
			continue
		}

		dueAt, hasFired := cronhealth.PreviousFireTime(cron.state.Schedule, now.Add(-cronMissedFireGrace))
		if !hasFired || !dueAt.After(*cron.missedFireCheckedThrough) {
			continue
		}

		_, isQuiet := quietCronNames[cron.state.Name]
		launched := cron.lastLaunchAt != nil && !cron.lastLaunchAt.Before(dueAt)
		if !launched && !isQuiet && !cron.hasBeenReportedQuiet {
			missed = append(missed, missedFiring{
				cronName:           cron.state.Name,
				scheduleExpression: cron.state.ScheduleExpression,
				dueAt:              dueAt,
			})
			// The checkpoint moves only once the note is posted, below, so a
			// failed post is retried rather than lost.
			continue
		}

		if err := s.db.SetCronMissedFireCheckedThrough(cron.cronID, dueAt); err != nil {
			s.logger.Printf("Cron health: failed to record that '%v' was checked through %v: %v", cron.state.Name, dueAt, err)
		}
	}

	if len(missed) == 0 {
		return
	}

	notification := buildCronMissedNotification(missed)
	if err := s.db.CreateNotification(notification); err != nil {
		s.logger.Printf("Cron health: failed to post the missed-firing notification: %v", err)
		return
	}

	reportedNames := make([]string, 0, len(missed))
	for _, firing := range missed {
		reportedNames = append(reportedNames, firing.cronName)
		for _, cron := range monitored {
			if cron.state.Name != firing.cronName {
				continue
			}
			if err := s.db.SetCronMissedFireCheckedThrough(cron.cronID, firing.dueAt); err != nil {
				s.logger.Printf("Cron health: failed to record that '%v' was reported missed: %v", firing.cronName, err)
			}
			break
		}
	}
	s.logger.Printf("Cron health: reported %d missed firing(s): %v", len(missed), strings.Join(reportedNames, ", "))
}

// buildCronMissedNotification composes the note for scheduled firings that
// never launched. Pure so its wording is testable without a database.
func buildCronMissedNotification(missed []missedFiring) *database.Notification {
	title := fmt.Sprintf("%d cron jobs missed a scheduled run", len(missed))
	if len(missed) == 1 {
		title = fmt.Sprintf("%v missed its scheduled run at %v", missed[0].cronName, missed[0].dueAt.Local().Format("2006-01-02 15:04"))
	}

	var body strings.Builder
	body.WriteString("These cron jobs were due to launch and no launch was recorded:\n\n")
	for _, firing := range missed {
		fmt.Fprintf(
			&body,
			"- **%v** — due at %v on its '%v' schedule\n",
			sanitizeNotificationLine(firing.cronName),
			firing.dueAt.Local().Format("2006-01-02 15:04"),
			sanitizeNotificationLine(firing.scheduleExpression),
		)
	}
	body.WriteString("\nA firing is called missed when no launch has been recorded ")
	fmt.Fprintf(&body, "%v after it was due. ", describeGrace(cronMissedFireGrace))
	body.WriteString("A common cause is the machine or the AgenC server being off at that time; launchd does not replay a fire missed across a shutdown. ")
	body.WriteString("Each missed firing is mentioned once.\n\n")
	body.WriteString("`agenc cron history <name>` shows one cron's recent runs, and `agenc cron run <name>` runs it now.\n")

	return &database.Notification{
		ID:           uuid.New().String(),
		Kind:         cronMissedNotificationKind,
		Title:        sanitizeNotificationLine(title),
		BodyMarkdown: body.String(),
	}
}

// describeGrace renders the grace period for the note.
func describeGrace(d time.Duration) string {
	return fmt.Sprintf("%d minutes", int(d.Minutes()))
}

// reportQuietCrons posts a single notification naming every cron that just went
// quiet, then records that each has been reported.
//
// One notification rather than one per cron: the outage this monitor was built
// for took six crons at once, and six separate notes would have been six times
// the noise carrying the same news.
func (s *Server) reportQuietCrons(findings []cronhealth.Finding, monitored []monitoredCron, now time.Time) {
	launchdNotes := make(map[string]string, len(findings))
	for _, finding := range findings {
		for _, cron := range monitored {
			if cron.state.Name == finding.CronName {
				launchdNotes[finding.CronName] = s.describeLaunchdJob(cron.cronID)
				break
			}
		}
	}

	notification := buildCronQuietNotification(findings, launchdNotes)
	if err := s.db.CreateNotification(notification); err != nil {
		// Leaving the crons unmarked means the next cycle tries again, which is
		// the right way round: a repeated note beats a silent one.
		s.logger.Printf("Cron health: failed to post the quiet-cron notification: %v", err)
		return
	}

	reportedNames := make([]string, 0, len(findings))
	for _, finding := range findings {
		reportedNames = append(reportedNames, finding.CronName)
		for _, cron := range monitored {
			if cron.state.Name != finding.CronName {
				continue
			}
			if err := s.db.SetCronQuietNotifiedAt(cron.cronID, &now); err != nil {
				s.logger.Printf("Cron health: failed to record that '%v' was reported quiet: %v", finding.CronName, err)
			}
			break
		}
	}
	s.logger.Printf("Cron health: reported %d quiet cron(s): %v", len(findings), strings.Join(reportedNames, ", "))
}

// gatherMonitoredCrons assembles the monitor's view of every enabled cron. It
// also records crons it has not seen before and forgets ones it no longer
// watches, which together are the monitor's memory between cycles.
func (s *Server) gatherMonitoredCrons(now time.Time) ([]monitoredCron, error) {
	// A config that has never loaded reads as "no crons are configured", which
	// is indistinguishable from the user having deleted them all. Acting on it
	// would forget every cron's first-seen clock, which for a weekly cron buys
	// a genuinely dead job another fortnight of silence. Skip the cycle and say
	// why instead.
	if s.cachedConfig.Load() == nil {
		return nil, stacktrace.NewError("no config has loaded yet, so which crons are enabled cannot be determined")
	}

	enabledCrons := map[string]config.CronConfig{}
	for name, cronCfg := range s.getConfig().Crons {
		// A cron with no ID was never synced to launchd and has no mission
		// history to look up; the syncer skips it and logs why.
		if cronCfg.ID == "" || !cronCfg.IsEnabled() {
			continue
		}
		enabledCrons[name] = cronCfg
	}

	storedStates, err := s.db.ListCronMonitorStates()
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read stored cron monitor state")
	}
	storedStatesByCronID := make(map[string]*database.CronMonitorState, len(storedStates))
	for _, storedState := range storedStates {
		storedStatesByCronID[storedState.CronID] = storedState
	}

	s.forgetUnwatchedCrons(enabledCrons, storedStates)

	lastMissionByCronID, err := s.readLastCronMissionTimes()
	if err != nil {
		return nil, err
	}

	monitored := make([]monitoredCron, 0, len(enabledCrons))
	for name, cronCfg := range enabledCrons {
		firstSeenAt := now
		var hasBeenReportedQuiet bool
		var storedLastLaunchAt, missedFireCheckedThrough *time.Time
		if storedState, isKnown := storedStatesByCronID[cronCfg.ID]; isKnown {
			firstSeenAt = storedState.FirstSeenAt
			hasBeenReportedQuiet = storedState.QuietNotifiedAt != nil
			storedLastLaunchAt = storedState.LastLaunchAt
			missedFireCheckedThrough = storedState.MissedFireCheckedThrough
		} else if err := s.db.RecordCronFirstSeen(cronCfg.ID, now); err != nil {
			// Without a stable reference point this cron cannot be judged
			// without risking a false report, so leave it for the next cycle.
			s.logger.Printf("Cron health: skipping '%v', failed to record when it was first seen: %v", name, err)
			continue
		}

		// A schedule agenc cannot parse was never handed to launchd. The
		// judgment layer treats that as its own reason for a cron being silent.
		schedule, err := launchd.ParseCronExpression(cronCfg.Schedule)
		if err != nil {
			schedule = nil
		}

		state := cronhealth.CronState{
			Name:               name,
			ScheduleExpression: cronCfg.Schedule,
			Schedule:           schedule,
			FirstSeenAt:        firstSeenAt,
		}
		// The latest launch is whichever is later: the monitor's own record,
		// or a mission it can see. The record is what survives the nightly
		// mission prune, so a launch is copied into it the first cycle it is
		// visible.
		lastLaunchAt := storedLastLaunchAt
		if lastMissionAt, hasRun := lastMissionByCronID[cronCfg.ID]; hasRun {
			// Compared at the stored precision, so a launch already recorded
			// is not rewritten every cycle for its sub-second remainder.
			if lastLaunchAt == nil || lastMissionAt.Truncate(time.Second).After(*lastLaunchAt) {
				lastLaunchAt = &lastMissionAt
				if err := s.db.SetCronLastLaunchAt(cronCfg.ID, lastMissionAt); err != nil {
					s.logger.Printf("Cron health: failed to record the latest launch of '%v': %v", name, err)
				}
			}
		}
		state.LastMissionAt = lastLaunchAt

		monitored = append(monitored, monitoredCron{
			cronID:                   cronCfg.ID,
			state:                    state,
			hasBeenReportedQuiet:     hasBeenReportedQuiet,
			lastLaunchAt:             lastLaunchAt,
			missedFireCheckedThrough: missedFireCheckedThrough,
		})
	}

	sortMonitoredCronsByName(monitored)
	return monitored, nil
}

// forgetUnwatchedCrons deletes stored state for crons that have been removed or
// disabled, so that re-enabling one starts its clock fresh rather than making it
// look overdue by however long it sat disabled.
func (s *Server) forgetUnwatchedCrons(enabledCrons map[string]config.CronConfig, storedStates []*database.CronMonitorState) {
	watchedCronIDs := make(map[string]bool, len(enabledCrons))
	for _, cronCfg := range enabledCrons {
		watchedCronIDs[cronCfg.ID] = true
	}

	for _, storedState := range storedStates {
		if watchedCronIDs[storedState.CronID] {
			continue
		}
		if err := s.db.DeleteCronMonitorState(storedState.CronID); err != nil {
			s.logger.Printf("Cron health: failed to forget state for cron '%v': %v", storedState.CronID, err)
		}
	}
}

// readLastCronMissionTimes returns, per cron ID, when that cron most recently
// produced a mission. A mission carrying the cron's source ID is the evidence
// that the cron actually fired; its absence is the whole signal this monitor
// watches for.
func (s *Server) readLastCronMissionTimes() (map[string]time.Time, error) {
	source := CronMissionSource
	// Archived missions still prove the cron fired, so they count.
	missions, err := s.db.ListMissions(database.ListMissionsParams{IncludeArchived: true, Source: &source})
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to list cron-created missions")
	}

	lastMissionByCronID := map[string]time.Time{}
	for _, mission := range missions {
		if mission.SourceID == nil || *mission.SourceID == "" {
			continue
		}
		// `agenc cron run` writes a mission carrying this same source, but a run
		// the user launched by hand proves nothing about whether launchd is
		// still firing the schedule -- and reaching for it is most likely
		// exactly when something is broken. Counting it would restart the quiet
		// clock on a cron that is still dead, and the monitor would then say
		// nothing for another two of its cadences.
		if mission.SourceMetadata != nil {
			if _, trigger := parseCronSourceMetadata(*mission.SourceMetadata); trigger == ManualCronTrigger {
				continue
			}
		}
		previous, isKnown := lastMissionByCronID[*mission.SourceID]
		if !isKnown || mission.CreatedAt.After(previous) {
			lastMissionByCronID[*mission.SourceID] = mission.CreatedAt
		}
	}
	return lastMissionByCronID, nil
}

// describeLaunchdJob returns launchd's account of a cron's most recent spawn, or
// an empty string when it cannot be read.
//
// Strictly best-effort enrichment for a cron that has already been found quiet:
// it explains *why* a cron stopped, which is the fact that took an entire
// investigation to surface the last time this happened. It must never decide
// whether a finding is reported.
func (s *Server) describeLaunchdJob(cronID string) string {
	// The test environment deliberately never registers plists, so asking
	// launchd about them would report a failure that is really a test-env
	// property.
	if config.IsTestEnv() {
		return ""
	}

	label := launchd.CronToLabel(config.GetCronPlistPrefix(s.agencDirpath), cronID)
	status, err := launchd.NewManager().GetJobStatus(label)
	if err != nil {
		s.logger.Printf("Cron health: could not read launchd status for cron '%v': %v", cronID, err)
		return ""
	}
	return status.Describe()
}

// buildCronQuietNotification composes the note the user reads. Pure so its
// wording is testable without a database.
//
// The register is deliberately a colleague mentioning something rather than a
// monitoring system escalating: this reports that a cron has stopped happening,
// which is worth knowing and is not an emergency.
func buildCronQuietNotification(findings []cronhealth.Finding, launchdNotes map[string]string) *database.Notification {
	title := fmt.Sprintf("%d cron jobs haven't run in a while", len(findings))
	if len(findings) == 1 {
		title = fmt.Sprintf("%v hasn't run in a while", findings[0].CronName)
	}

	var body strings.Builder
	body.WriteString("Heads up — these cron jobs haven't produced a mission recently:\n\n")
	for _, finding := range findings {
		fmt.Fprintf(
			&body,
			"- **%v** — %v",
			sanitizeNotificationLine(finding.CronName),
			sanitizeNotificationLine(finding.Detail),
		)
		if launchdNote := launchdNotes[finding.CronName]; launchdNote != "" {
			body.WriteString(". ")
			body.WriteString(sanitizeNotificationLine(launchdNote))
		}
		body.WriteString("\n")
	}

	body.WriteString("\nAgenC watches for this by looking for a mission from each cron, and mentions a cron once when it goes quiet. ")
	body.WriteString("If it starts producing missions again and later goes quiet a second time, you'll get a fresh note.\n\n")
	body.WriteString("`agenc cron history <name>` shows one cron's recent runs.\n")

	return &database.Notification{
		ID:           uuid.New().String(),
		Kind:         cronQuietNotificationKind,
		Title:        sanitizeNotificationLine(title),
		BodyMarkdown: body.String(),
	}
}

// collectCronStates extracts the judgeable state from the monitor's view.
func collectCronStates(monitored []monitoredCron) []cronhealth.CronState {
	states := make([]cronhealth.CronState, 0, len(monitored))
	for _, cron := range monitored {
		states = append(states, cron.state)
	}
	return states
}

// indexFindingsByCronName keys findings by cron name, which is unique because
// crons are a map in config.yml.
func indexFindingsByCronName(findings []cronhealth.Finding) map[string]cronhealth.Finding {
	byName := make(map[string]cronhealth.Finding, len(findings))
	for _, finding := range findings {
		byName[finding.CronName] = finding
	}
	return byName
}

// sortMonitoredCronsByName gives every pass a stable order, so the crons listed
// in a notification do not shuffle between cycles. Config stores crons in a map,
// whose iteration order Go deliberately randomises.
func sortMonitoredCronsByName(monitored []monitoredCron) {
	sort.Slice(monitored, func(i, j int) bool {
		return monitored[i].state.Name < monitored[j].state.Name
	})
}
