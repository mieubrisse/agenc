package terminal

import (
	"fmt"
	"sort"
	"strconv"
)

// Fake is an in-memory Backend for tests. It lives in a non-test file so other
// packages' tests can import it. It is not safe for concurrent use.
type Fake struct {
	Calls         []string         // method names, in call order
	Err           map[string]error // returned by the method of that name, when set
	RespawnNewID  string           // returned by RespawnPane; empty means the input pane ID
	NotSolePane   map[string]bool  // panes for which SetTitle reports applied=false
	PoolName      string           // session SessionOfPane reports for a pane no user session shows
	CarriesStatus bool             // returned by TitleCarriesStatus

	LocationSessionID string // session ID WindowLocation reports
	LocationWindowID  string // window ID WindowLocation reports
	LocationTabIndex  int    // tab place WindowLocation reports
	LocationAskedPane string // pane ID of the last WindowLocation call

	Titles    map[string]string   // paneID -> last applied title
	Keys      map[string][]string // paneID -> every key sent
	Respawned map[string]int      // paneID -> successful RespawnPane calls
	Commands  map[string]string   // paneID -> command its pool window was created or last respawned with

	pool     map[string]bool            // pane IDs in the pool session
	sessions map[string]map[string]bool // user session -> pane IDs it shows
	nextID   int
}

var _ Backend = (*Fake)(nil)

// FakePaster is a Fake that also implements Paster, recording each paste.
type FakePaster struct {
	*Fake
	Pasted map[string][]string // paneID -> every text pasted
}

var _ Paster = (*FakePaster)(nil)

// NewFakePaster returns an empty FakePaster.
func NewFakePaster() *FakePaster {
	return &FakePaster{Fake: NewFake(), Pasted: map[string][]string{}}
}

// Paste records text under paneID after the usual Fake error injection (the call name is "Paste").
func (f *FakePaster) Paste(paneID, text string) error {
	if err := f.call("Paste"); err != nil {
		return err
	}
	f.Pasted[paneID] = append(f.Pasted[paneID], text)
	return nil
}

// WindowLocation records paneID in LocationAskedPane and returns the configured
// session, window and tab place after the usual Fake error injection (the call name is
// "WindowLocation").
func (f *Fake) WindowLocation(paneID string) (string, string, int, error) {
	f.LocationAskedPane = paneID
	if err := f.call("WindowLocation"); err != nil {
		return "", "", 0, err
	}
	return f.LocationSessionID, f.LocationWindowID, f.LocationTabIndex, nil
}

// NewFake returns an empty Fake.
func NewFake() *Fake {
	return &Fake{
		PoolName:    "pool",
		Err:         map[string]error{},
		NotSolePane: map[string]bool{},
		Titles:      map[string]string{},
		Keys:        map[string][]string{},
		Respawned:   map[string]int{},
		Commands:    map[string]string{},
		pool:        map[string]bool{},
		sessions:    map[string]map[string]bool{},
		nextID:      1,
	}
}

// call records the method and returns any error injected for it.
func (f *Fake) call(method string) error {
	f.Calls = append(f.Calls, method)
	return f.Err[method]
}

func (f *Fake) Name() string { _ = f.call("Name"); return "fake" }

func (f *Fake) RequireRunning() error { return f.call("RequireRunning") }

func (f *Fake) EnsurePool() error { return f.call("EnsurePool") }

func (f *Fake) EnsureSession(name string) error {
	if err := f.call("EnsureSession"); err != nil {
		return err
	}
	if f.sessions[name] == nil {
		f.sessions[name] = map[string]bool{}
	}
	return nil
}

func (f *Fake) CreatePoolWindow(windowName, command string) (string, error) {
	if err := f.call("CreatePoolWindow"); err != nil {
		return "", err
	}
	id := strconv.Itoa(f.nextID)
	f.nextID++
	f.pool[id] = true
	f.Commands[id] = command
	return id, nil
}

func (f *Fake) DestroyWindow(paneID string) error {
	if err := f.call("DestroyWindow"); err != nil {
		return err
	}
	delete(f.pool, paneID)
	for _, panes := range f.sessions {
		delete(panes, paneID)
	}
	return nil
}

func (f *Fake) KillOtherPanesInWindow(keepPaneID string) { _ = f.call("KillOtherPanesInWindow") }

func (f *Fake) PaneInSession(paneID, session string) bool {
	if err := f.call("PaneInSession"); err != nil {
		return false
	}
	if session == f.PoolName {
		return f.pool[paneID]
	}
	return f.sessions[session][paneID]
}

func (f *Fake) PaneExists(paneID string) bool {
	if err := f.call("PaneExists"); err != nil {
		return false
	}
	return f.pool[paneID]
}

func (f *Fake) ListMissionPanes(withPIDs bool) ([]PaneInfo, error) {
	if err := f.call("ListMissionPanes"); err != nil {
		return nil, err
	}
	var panes []PaneInfo
	for id := range f.pool {
		pid, _ := strconv.Atoi(id) // the fake's PID is its pane number
		panes = append(panes, PaneInfo{PaneID: id, PID: pid})
	}
	sort.Slice(panes, func(i, j int) bool { return panes[i].PaneID < panes[j].PaneID })
	return panes, nil
}

func (f *Fake) SessionOfPane(paneID string) (string, error) {
	if err := f.call("SessionOfPane"); err != nil {
		return "", err
	}
	if !f.pool[paneID] {
		return "", fmt.Errorf("no such pane %q", paneID)
	}
	var shown []string
	for session, panes := range f.sessions {
		if panes[paneID] {
			shown = append(shown, session)
		}
	}
	if len(shown) == 0 {
		return f.PoolName, nil
	}
	sort.Strings(shown)
	return shown[0], nil
}

func (f *Fake) LinkedSessions() (map[string][]string, error) {
	if err := f.call("LinkedSessions"); err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for session, panes := range f.sessions {
		for id := range panes {
			out[id] = append(out[id], session)
		}
	}
	for id := range out {
		sort.Strings(out[id])
	}
	return out, nil
}

func (f *Fake) ShowWindow(paneID, session string, focus bool) error {
	if err := f.call("ShowWindow"); err != nil {
		return err
	}
	if !f.pool[paneID] {
		return fmt.Errorf("no such pane %q", paneID)
	}
	if f.sessions[session] == nil {
		f.sessions[session] = map[string]bool{}
	}
	f.sessions[session][paneID] = true
	return nil
}

func (f *Fake) FocusWindow(paneID, session string) { _ = f.call("FocusWindow") }

func (f *Fake) HideWindow(paneID, session string) error {
	if err := f.call("HideWindow"); err != nil {
		return err
	}
	delete(f.sessions[session], paneID)
	return nil
}

func (f *Fake) SetTitle(paneID, title string) (bool, error) {
	if err := f.call("SetTitle"); err != nil {
		return false, err
	}
	if f.NotSolePane[paneID] {
		return false, nil
	}
	f.Titles[paneID] = title
	return true, nil
}

// TitleCarriesStatus returns the CarriesStatus field.
func (f *Fake) TitleCarriesStatus() bool { return f.CarriesStatus }

func (f *Fake) SendKeys(paneID string, keys []string) error {
	if err := f.call("SendKeys"); err != nil {
		return err
	}
	f.Keys[paneID] = append(f.Keys[paneID], keys...)
	return nil
}

func (f *Fake) RespawnPane(paneID, command string, beforeRespawn func() error) (string, error) {
	if err := f.call("RespawnPane"); err != nil {
		return "", err
	}
	if beforeRespawn != nil {
		if err := beforeRespawn(); err != nil {
			return "", err
		}
	}
	f.Respawned[paneID]++
	if f.RespawnNewID == "" || f.RespawnNewID == paneID {
		f.Commands[paneID] = command
		return paneID, nil
	}
	newID := f.RespawnNewID
	f.Commands[newID] = command
	if f.pool[paneID] {
		delete(f.pool, paneID)
		f.pool[newID] = true
	}
	for _, panes := range f.sessions {
		if panes[paneID] {
			delete(panes, paneID)
			panes[newID] = true
		}
	}
	return newID, nil
}
