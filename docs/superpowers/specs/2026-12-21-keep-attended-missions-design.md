Keep Attended Missions Running: Design
=====================================

Intent
------

The idle-timeout loop (`internal/server/idle_timeout.go`) stops any mission whose conversation log has been quiet for 30 minutes, unless the mission counts as attached. Under the Rex backend a mission counts as attached only when its block sits in a session other than the pool, and a user whose only Rex session is the pool therefore loses every mission they started by hand after 30 idle minutes. The pane closes with the wrapper, so to the user the mission vanishes.

The maintainer's rule: a mission a person started stays running until that person chooses to stop, archive or remove it. Only unattended missions (cron runs, and missions spawned with `--headless`) are stopped automatically.

Goals
-----

- The idle timeout never stops an attended mission, whatever its idle time, the hard ceiling included.
- Unattended missions are stopped exactly as today: the 30-minute threshold, the wrapper-state veto and the 6-hour ceiling (`shouldReapMission`, `internal/server/idle_timeout.go`) are unchanged for them.
- Missions that existed before the change are classified without a backfill.

Non-goals
---------

- Making the 30-minute threshold configurable.
- Changing how Rex or tmux decide whether a pane is attached.
- Any automatic clean-up of attended missions left running. Stopping or archiving a forgotten one stays the user's job.

Anti-goals
----------

- A rule that lets unattended missions pile up. Headless spawns made by scripts outside cron carry no cron ID, so the cron ID alone must not be the signal.

Approaches
----------

1. **Record whether a mission is unattended when it is created, and have the idle timeout skip every attended one.** Chosen. AgenC already decides "unattended" at spawn (`req.Headless || req.Source == CronMissionSource` in `spawnWrapper`, `internal/server/missions.go:962`) but does not store it; the comment in `reloadMissionInPlace` (`internal/server/missions.go:1842`) says "headless is not stored". Storing it makes the rule exact.
2. **Teach the Rex backend to count a block in the pool session as attached when a Rex client is viewing it.** Rejected: it spares a mission only while it is on screen, which is not the rule.
3. **Make the threshold configurable.** Rejected: missions still vanish, only later.

Design
------

- A new nullable `unattended` column on `missions`, added by an idempotent migration, and listed in `docs/system-architecture.md` with the schema.
- Set at creation from the create request: true when the request is headless or its source is cron, false otherwise. Every creation path that takes a create request (new, clone) records it.
- A row whose column is NULL (created before the change) is classified from its source: `cron` is unattended, anything else is attended.
- `shouldReapMission` takes the classification and returns false first for an attended mission, before the threshold and the ceiling. The loop's fast path skips attended missions before the wrapper probe.
- `docs/system-architecture.md`'s idle-timeout section states the new rule.

Left to the builder
-------------------

- Field and helper names, and whether the NULL fallback lives in the scanner or a method on `Mission`.
- Whether `reloadMissionInPlace` should read the stored value instead of inferring from linked sessions. Out of scope unless it falls out naturally; note it in the pull request if not done.
