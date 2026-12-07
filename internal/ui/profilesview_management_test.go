package ui

// profilesview_management_test.go drives the profile management screen
// through the REAL key dispatch path — updateProfiles and
// updateProfileForm, exactly as a user's keystrokes travel — rather than
// calling its handlers directly. profilesview_test.go already pins the
// live-mutation BEHAVIOUR at the method level (enable/disable/delete/rename);
// this file closes the coverage gap in the key-dispatch layer itself
// (updateProfiles, profileFormFocusNext/Prev, currentProfile,
// openProfileEditForm, submitProfileForm's validation branches) and extends
// the block-until-idle gate to the actual keys a user presses ('d', 't')
// rather than only the model methods they call. Driven entirely with
// providerfake — no real backend.

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/lullabot/sandbar/internal/profiles"
	"github.com/lullabot/sandbar/internal/provider"
	"github.com/lullabot/sandbar/internal/providerfake"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/vm"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// TestManagementScreenKeyDrivenCreateEditToggleDelete drives the ENTIRE
// profile management lifecycle through real keys, start to finish: opening
// the screen, a boundary-clamped cursor, refusing to delete the permanent
// Local profile, creating a RemoteSSH profile (with the validation errors a
// user would actually hit along the way), editing it (cancel, then a real
// connection-field change that rebuilds its live binding), toggling it
// disabled/enabled, and deleting it with a confirm/cancel round trip before
// the real confirm.
func TestManagementScreenKeyDrivenCreateEditToggleDelete(t *testing.T) {
	isolateHostState(t)
	m := New(singleFleet(&providerfake.Provider{}, registry.LocalScope)).(model)
	m = resized(m, 100, 30)

	next, _ := m.Update(runeKey('p'))
	m = next.(model)
	if m.view != viewProfiles {
		t.Fatalf("'p' should open the profile management screen, got view %v", m.view)
	}
	if len(m.profileList()) != 1 {
		t.Fatalf("zero-config: expected exactly 1 seeded profile, got %d", len(m.profileList()))
	}

	// The cursor clamps at both boundaries with only one profile.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m = next.(model)
	if m.profileCursor != 0 {
		t.Fatalf("cursor should clamp at 0 on Up, got %d", m.profileCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(model)
	if m.profileCursor != 0 {
		t.Fatalf("cursor should clamp at 0 on Down with only one profile, got %d", m.profileCursor)
	}

	// The permanent Local profile refuses deletion even via the real key.
	next, _ = m.Update(runeKey('d'))
	m = next.(model)
	if !strings.Contains(m.profileMsg, "permanent") {
		t.Fatalf("deleting Local via 'd' should refuse, got message %q", m.profileMsg)
	}
	if m.profileConfirmDeleteID != "" {
		t.Fatal("no delete confirmation should be pending for the permanent Local profile")
	}

	// 'n' opens the type picker; enter on its default (Remote SSH) selection
	// opens a blank create form — the picker itself is pinned in its own
	// focused test (TestProfileTypePickerCreateEntryPoint) below.
	next, _ = m.Update(runeKey('n'))
	m = next.(model)
	if m.view != viewProfileTypePicker {
		t.Fatalf("'n' should open the type picker, got view %v", m.view)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if m.view != viewProfileForm || m.profileFormID != "" || m.profileFormType != profiles.TypeRemoteSSH {
		t.Fatalf("selecting Remote SSH should open a blank create form, view=%v id=%q type=%v", m.view, m.profileFormID, m.profileFormType)
	}

	// Validation: empty name.
	next, _ = m.Update(ctrlKey('s'))
	m = next.(model)
	if m.view != viewProfileForm {
		t.Fatal("an invalid submit must not leave the form")
	}
	if m.profileFormErr == nil || !strings.Contains(m.profileFormErr.Error(), "name is required") {
		t.Fatalf("empty name error = %v, want it to mention name is required", m.profileFormErr)
	}

	// Type the name via real keys, tab to Host, submit with no host/user yet.
	m = typeInto(m, "build-host")
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model)
	if m.profileFormFocus != pfHost {
		t.Fatalf("tab should advance focus to Host, got %d", m.profileFormFocus)
	}
	next, _ = m.Update(ctrlKey('s'))
	m = next.(model)
	if m.profileFormErr == nil || !strings.Contains(m.profileFormErr.Error(), "host and user are required") {
		t.Fatalf("missing host/user error = %v", m.profileFormErr)
	}

	m = typeInto(m, "example.com")
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model)
	if m.profileFormFocus != pfUser {
		t.Fatalf("tab should advance focus to User, got %d", m.profileFormFocus)
	}
	m = typeInto(m, "dev")

	// shift+tab walks focus BACKWARD.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	m = next.(model)
	if m.profileFormFocus != pfHost {
		t.Fatalf("shift+tab should move focus back to Host, got %d", m.profileFormFocus)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model) // User
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model) // Port
	if m.profileFormFocus != pfPort {
		t.Fatalf("tab should now be on Port, got %d", m.profileFormFocus)
	}

	// An invalid port is rejected.
	m = typeInto(m, "not-a-number")
	next, _ = m.Update(ctrlKey('s'))
	m = next.(model)
	if m.profileFormErr == nil || !strings.Contains(m.profileFormErr.Error(), "port must be a positive number") {
		t.Fatalf("invalid port error = %v", m.profileFormErr)
	}

	// Clear the bad port and enter a valid one.
	m.profileInputs[pfPort].SetValue("")
	m = typeInto(m, "2222")

	next, _ = m.Update(ctrlKey('s'))
	m = next.(model)
	if m.view != viewProfiles {
		t.Fatalf("a valid create should return to the profile list, got view %v", m.view)
	}
	if len(m.profileList()) != 2 {
		t.Fatalf("expected 2 profiles after create, got %d", len(m.profileList()))
	}

	created, ok := m.profileStore.GetByName("build-host")
	if !ok {
		t.Fatal("the created profile should be findable by name")
	}
	if created.Host != "example.com" || created.User != "dev" || created.Port != 2222 {
		t.Fatalf("created profile = %+v, want host=example.com user=dev port=2222", created)
	}
	if idx, ok := m.memberIndexByProfileID(created.ID); !ok || m.members[idx].state != connConnecting {
		t.Fatalf("creating an enabled profile should spin up a connecting member, ok=%v", ok)
	}

	// Move the cursor onto the new profile and open it for EDIT.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(model)
	if m.profileCursor != 1 {
		t.Fatalf("cursor should be on the new profile, got %d", m.profileCursor)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if m.view != viewProfileForm || m.profileFormID != created.ID {
		t.Fatalf("enter should open the edit form for the selected profile, view=%v id=%q", m.view, m.profileFormID)
	}
	if got := m.profileInputs[pfName].Value(); got != "build-host" {
		t.Fatalf("edit form should be pre-filled with the profile's name, got %q", got)
	}
	if got := m.profileInputs[pfHost].Value(); got != "example.com" {
		t.Fatalf("edit form should be pre-filled with the profile's host, got %q", got)
	}

	// Cancel the edit with esc: no changes persisted, back to the list.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(model)
	if m.view != viewProfiles {
		t.Fatalf("esc should return to the profile list, got view %v", m.view)
	}
	if got, _ := m.profileStore.Get(created.ID); got.Host != "example.com" {
		t.Fatalf("cancelling the edit must not change anything, got host %q", got.Host)
	}

	// Re-open the edit and this time actually change a CONNECTION field and
	// save it — submitProfileForm's EDIT branch, and submitProfileEdit's
	// "connection changed on an enabled profile" rebuild branch.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	m.profileInputs[pfHost].SetValue("otherhost.example.com")
	next, _ = m.Update(ctrlKey('s'))
	m = next.(model)
	if m.view != viewProfiles {
		t.Fatalf("a valid edit-save should return to the profile list, got view %v", m.view)
	}
	got, ok := m.profileStore.Get(created.ID)
	if !ok || got.Host != "otherhost.example.com" {
		t.Fatalf("the connection-field edit should have persisted, got %+v", got)
	}

	// TOGGLE (disable) via 't'.
	next, _ = m.Update(runeKey('t'))
	m = next.(model)
	if m.profileMsg != "" {
		t.Fatalf("disabling an idle profile should not be refused, got %q", m.profileMsg)
	}
	idx, ok := m.memberIndexByProfileID(created.ID)
	if !ok || m.members[idx].state != connDisabled {
		t.Fatalf("'t' should disable the connected profile, ok=%v state=%v", ok, m.members[idx].state)
	}

	// TOGGLE again (re-enable).
	next, _ = m.Update(runeKey('t'))
	m = next.(model)
	idx, ok = m.memberIndexByProfileID(created.ID)
	if !ok || m.members[idx].state != connConnecting {
		t.Fatalf("'t' should re-enable and start reconnecting, ok=%v state=%v", ok, m.members[idx].state)
	}

	// DELETE with confirmation: 'd' raises the prompt, 'n' cancels it.
	next, _ = m.Update(runeKey('d'))
	m = next.(model)
	if m.profileConfirmDeleteID != created.ID {
		t.Fatalf("'d' should raise a delete confirmation for %q, got %q", created.ID, m.profileConfirmDeleteID)
	}
	// The list view itself renders the confirmation prompt and its own
	// (distinct) footer while a delete is pending.
	if view := m.profilesView(); !strings.Contains(view, "Delete profile") || !strings.Contains(view, "build-host") {
		t.Fatalf("profilesView() should render the pending delete confirmation:\n%s", view)
	}
	next, _ = m.Update(runeKey('n'))
	m = next.(model)
	if m.profileConfirmDeleteID != "" {
		t.Fatal("'n' should cancel the pending delete confirmation")
	}
	if _, ok := m.profileStore.Get(created.ID); !ok {
		t.Fatal("cancelling the confirm must leave the profile in place")
	}

	// 'd' then 'y' actually deletes.
	next, _ = m.Update(runeKey('d'))
	m = next.(model)
	next, _ = m.Update(runeKey('y'))
	m = next.(model)
	if _, ok := m.profileStore.Get(created.ID); ok {
		t.Fatal("'y' should confirm the delete")
	}
	if _, ok := m.memberIndexByProfileID(created.ID); ok {
		t.Fatal("the deleted profile's member should be gone")
	}
	if len(m.profileList()) != 1 {
		t.Fatalf("expected back to 1 profile after delete, got %d", len(m.profileList()))
	}

	// Back to the board.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(model)
	if m.view != viewBoard {
		t.Fatalf("esc from the profile list should return to the board, got view %v", m.view)
	}
}

// TestManagementScreenDeleteAndToggleViaKeyRefusedWhileJobInFlight extends
// the block-until-idle gate (profilesview_test.go's
// TestProfileDisableRefusedWhileJobInFlight, which drives disableProfile/
// deleteProfile directly) to the actual KEYS a user presses on the
// management list — 'd' and 't' — confirming the gate holds at the real
// dispatch layer, not just in the underlying methods.
func TestManagementScreenDeleteAndToggleViaKeyRefusedWhileJobInFlight(t *testing.T) {
	isolateHostState(t)

	p := seedRemoteProfile(t, "build-host", "example.com", "dev", 22)
	_, scope, err := buildProfileProvider(p)
	if err != nil {
		t.Fatalf("buildProfileProvider: %v", err)
	}
	fleet := provider.Fleet{
		{Profile: profiles.Profile{ID: profiles.LocalProfileID, Type: profiles.TypeLocal, Enabled: true}, Prov: &providerfake.Provider{}, Scope: registry.LocalScope},
		{Profile: p, Prov: &providerfake.Provider{}, Scope: scope},
	}
	m := New(fleet).(model)
	m = resized(m, 100, 30)

	if !m.jobs.begin(&job{key: provisionKey(scope, "building-vm"), state: jobRunning, cancel: func() {}}) {
		t.Fatal("seed a running job")
	}

	next, _ := m.Update(runeKey('p'))
	m = next.(model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown}) // cursor onto the remote profile
	m = next.(model)
	if m.profileCursor != 1 {
		t.Fatalf("cursor should be on the remote profile, got %d", m.profileCursor)
	}

	next, _ = m.Update(runeKey('d'))
	m = next.(model)
	if !strings.Contains(m.profileMsg, "building-vm") {
		t.Fatalf("'d' while a job is in flight should refuse naming it, got %q", m.profileMsg)
	}
	if m.profileConfirmDeleteID != "" {
		t.Fatal("no confirmation should be raised while the delete is refused")
	}

	next, _ = m.Update(runeKey('t'))
	m = next.(model)
	if !strings.Contains(m.profileMsg, "building-vm") {
		t.Fatalf("'t' while a job is in flight should refuse naming it, got %q", m.profileMsg)
	}
	idx, ok := m.memberIndexByProfileID(p.ID)
	if !ok || m.members[idx].state == connDisabled {
		t.Fatal("the profile must still be live — disable via 't' was refused")
	}

	// Once the job clears, the same keys succeed.
	if _, ok := m.jobs.finish(provisionKey(scope, "building-vm"), nil); !ok {
		t.Fatal("finish the seeded job")
	}
	next, _ = m.Update(runeKey('t'))
	m = next.(model)
	if m.profileMsg != "" {
		t.Fatalf("'t' should succeed once the job is no longer in flight, got %q", m.profileMsg)
	}
	idx, ok = m.memberIndexByProfileID(p.ID)
	if !ok || m.members[idx].state != connDisabled {
		t.Fatalf("'t' should now disable the profile, ok=%v state=%v", ok, m.members[idx].state)
	}
}

// TestSubmitProfileEditRefusedWhileJobInFlightOnConnectionChange pins
// submitProfileEdit's own idle-gate branch directly: a CONNECTION-field edit
// (as opposed to a pure rename, which is never gated — see
// TestProfileRenameIsLiveAndNotGated in profilesview_test.go) is refused,
// naming the blocking job, and does not persist.
func TestSubmitProfileEditRefusedWhileJobInFlightOnConnectionChange(t *testing.T) {
	isolateHostState(t)

	p := seedRemoteProfile(t, "build-host", "example.com", "dev", 22)
	_, scope, err := buildProfileProvider(p)
	if err != nil {
		t.Fatalf("buildProfileProvider: %v", err)
	}
	fleet := provider.Fleet{
		{Profile: profiles.Profile{ID: profiles.LocalProfileID, Type: profiles.TypeLocal, Enabled: true}, Prov: &providerfake.Provider{}, Scope: registry.LocalScope},
		{Profile: p, Prov: &providerfake.Provider{}, Scope: scope},
	}
	m := New(fleet).(model)
	m = resized(m, 100, 30)

	if !m.jobs.begin(&job{key: provisionKey(scope, "building-vm"), state: jobRunning, cancel: func() {}}) {
		t.Fatal("seed a running job")
	}

	edited := p
	edited.Host = "otherhost.example.com" // a connection-field change, not a rename
	cmd := m.submitProfileEdit(edited)
	if cmd != nil {
		t.Fatal("a gated edit must not return a rebuild cmd")
	}
	if m.profileFormErr == nil || !strings.Contains(m.profileFormErr.Error(), "building-vm") {
		t.Fatalf("expected a job-in-flight refusal naming building-vm, got %v", m.profileFormErr)
	}
	got, ok := m.profileStore.Get(p.ID)
	if !ok || got.Host != "example.com" {
		t.Fatalf("the blocked edit must not have persisted, got %+v", got)
	}
}

// TestSkipDiskFlushToggleSavesAndRebuilds drives the "No disk flush" checkbox
// with real keys on the Local and Remote SSH edit forms, then checks the far
// side: the stored profile, and a rebuilt live binding. Without the rebuild
// the provider would keep the old setting and the next create would ignore
// the change.
func TestSkipDiskFlushToggleSavesAndRebuilds(t *testing.T) {
	isolateHostState(t)

	remote := seedRemoteProfile(t, "build-host", "example.com", "dev", 22)
	_, scope, err := buildProfileProvider(remote)
	if err != nil {
		t.Fatalf("buildProfileProvider: %v", err)
	}
	store, err := profiles.Load()
	if err != nil {
		t.Fatalf("load profiles store: %v", err)
	}
	local, ok := store.Get(profiles.LocalProfileID)
	if !ok {
		t.Fatal("the store did not seed a Local profile")
	}
	localProv, remoteProv := &providerfake.Provider{}, &providerfake.Provider{}
	fleet := provider.Fleet{
		{Profile: local, Prov: localProv, Scope: registry.LocalScope},
		{Profile: remote, Prov: remoteProv, Scope: scope},
	}
	m := New(fleet).(model)
	m = resized(m, 100, 30)

	for _, tc := range []struct {
		p    profiles.Profile
		prov provider.Provider
	}{{local, localProv}, {remote, remoteProv}} {
		m.openProfileEditForm(tc.p)
		if m.profileSkipDiskFlush {
			t.Fatalf("%s: the checkbox should prefill unchecked", tc.p.Type)
		}
		for tabs := 0; ; tabs++ {
			slots := m.profileFormSlots()
			if s := slots[m.profileFormFocus]; s.kind == pffCheckbox && s.check == pcSkipDiskFlush {
				break
			}
			if tabs > len(slots) {
				t.Fatalf("%s: tabbing never reached the No disk flush row", tc.p.Type)
			}
			next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			m = next.(model)
		}
		next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		m = next.(model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})
		m = next.(model)
		if m.profileFormErr != nil {
			t.Fatalf("%s: save failed: %v", tc.p.Type, m.profileFormErr)
		}

		got, ok := m.profileStore.Get(tc.p.ID)
		if !ok || !got.SkipDiskFlush {
			t.Fatalf("%s: stored profile SkipDiskFlush = %v, want true", tc.p.Type, got.SkipDiskFlush)
		}
		idx, ok := m.memberIndexByProfileID(tc.p.ID)
		if !ok {
			t.Fatalf("%s: the profile lost its member", tc.p.Type)
		}
		if m.members[idx].prov == tc.prov {
			t.Errorf("%s: the live binding was not rebuilt, so it still carries the old setting", tc.p.Type)
		}
	}
}

// TestProxmoxEditFormPrefillToggleSave drives the edit form for a seeded
// Proxmox profile through the REAL key-dispatch path (openProfileEditForm,
// then updateProfileForm exactly as a user's keystrokes travel): every field
// prefills from the stored profile, the insecure checkbox is the one field
// that is NOT a textinput.Model yet still participates in tab-based focus
// traversal and toggles on space, and saving persists the toggled value —
// with token_file carried as a PATH, never the token value itself, exactly
// like identity_path. This covers the EDIT path only — reaching the same
// form via create goes through the type picker, which
// TestProfileTypePickerCreateEntryPoint covers
// (openProfileEditForm already opens the form for an existing profile,
// whatever its type).
func TestProxmoxEditFormPrefillToggleSave(t *testing.T) {
	isolateHostState(t)

	p := seedProxmoxProfile(t, "cluster", "pve.example.com", "pve1", "sandbar")
	_, scope, err := buildProfileProvider(p)
	if err != nil {
		t.Fatalf("buildProfileProvider: %v", err)
	}
	fleet := provider.Fleet{
		{Profile: profiles.Profile{ID: profiles.LocalProfileID, Type: profiles.TypeLocal, Enabled: true}, Prov: &providerfake.Provider{}, Scope: registry.LocalScope},
		{Profile: p, Prov: &providerfake.Provider{}, Scope: scope},
	}
	m := New(fleet).(model)
	m = resized(m, 100, 30)

	// Give the stored profile a ca_file value too (seedProxmoxProfile leaves
	// it empty so the buildProfileProvider call just above stays a clean,
	// real construction) — through the model's OWN store instance, since
	// New() loaded an independent Store from the same profiles.yaml
	// seedProxmoxProfile already wrote to.
	withCA := p
	withCA.CAFile = "/etc/sandbar/pve-ca.pem"
	p, err = m.profileStore.Update(withCA)
	if err != nil {
		t.Fatalf("seed a ca_file value: %v", err)
	}

	cmd := m.openProfileEditForm(p)
	if cmd == nil {
		t.Fatal("opening the edit form should focus its first field")
	}
	if m.profileFormType != profiles.TypeProxmox {
		t.Fatalf("profileFormType = %v, want TypeProxmox", m.profileFormType)
	}

	// Every field prefilled from the stored profile.
	checks := []struct {
		name, got, want string
	}{
		{"name", m.profileInputs[ppName].Value(), "cluster"},
		{"host", m.profileInputs[ppHost].Value(), "pve.example.com"},
		{"node", m.profileInputs[ppNode].Value(), "pve1"},
		{"pool", m.profileInputs[ppPool].Value(), "sandbar"},
		{"storage", m.profileInputs[ppStorage].Value(), "local-lvm"},
		{"bridge", m.profileInputs[ppBridge].Value(), "vmbr0"},
		{"token_file", m.profileInputs[ppTokenFile].Value(), p.TokenFile},
		{"ca_file", m.profileInputs[ppCAFile].Value(), "/etc/sandbar/pve-ca.pem"},
		{"identity_path", m.profileInputs[ppIdentityPath].Value(), p.IdentityPath},
		// The optional three. A stored value must WIN over the placeholder:
		// showing this profile's fields as blank would say "on the default"
		// about three fields it deliberately overrides.
		{"user", m.profileInputs[ppUser].Value(), "dev"},
		{"image_storage", m.profileInputs[ppImageStorage].Value(), "nfs-images"},
		{"base_image", m.profileInputs[ppBaseImage].Value(), p.BaseImage},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s prefill = %q, want %q", c.name, c.got, c.want)
		}
	}
	if m.profileInsecure {
		t.Fatal("insecure should prefill false for this profile")
	}

	// Tab forward until the checkbox row has focus. Counted by walking rather
	// than by a hardcoded index so inserting a field into profileFormSlots
	// cannot silently retarget this test at the wrong row — the earlier
	// hardcoded count did exactly that when Identity path was added, and the
	// space below landed in a text input instead.
	tabs := 0
	for !m.profileFormFocusIsCheckbox() {
		next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		m = next.(model)
		if tabs++; tabs > len(m.profileFormSlots()) {
			t.Fatal("tabbing never reached the insecure checkbox row")
		}
	}

	// Space toggles it on.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	m = next.(model)
	if !m.profileInsecure {
		t.Fatal("space should toggle the insecure checkbox on")
	}

	// Enter must LEAVE the row (the footer promises "↓/enter next field"),
	// not toggle: a key that only ever flips the checkbox makes the row a
	// trap and silently disables TLS verification on each press.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if m.profileFormFocusIsCheckbox() {
		t.Fatal("enter on the checkbox should advance focus, not toggle in place")
	}
	if !m.profileInsecure {
		t.Fatal("enter must not have toggled the checkbox on its way past")
	}

	// And shift+tab back onto it, then tab forward again, must land on CA
	// file's textinput rather than sticking to the checkbox.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	m = next.(model)
	if !m.profileFormFocusIsCheckbox() {
		t.Fatal("shift+tab should walk back onto the checkbox")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(model)
	if m.profileFormFocusIsCheckbox() {
		t.Fatal("tab past the checkbox should land on the CA file text field")
	}

	// Save.
	next, cmd = m.Update(ctrlKey('s'))
	m = next.(model)
	if m.profileFormErr != nil {
		t.Fatalf("a valid edit-save should not error, got %v", m.profileFormErr)
	}
	if m.view != viewProfiles {
		t.Fatalf("a valid edit-save should return to the profile list, got view %v", m.view)
	}

	saved, ok := m.profileStore.Get(p.ID)
	if !ok {
		t.Fatal("the edited profile should still be in the store")
	}
	if !saved.Insecure {
		t.Fatal("the toggled insecure value should have been persisted")
	}
	if saved.TokenFile != p.TokenFile {
		t.Fatalf("token_file = %q, want the path unchanged (%q)", saved.TokenFile, p.TokenFile)
	}
	if strings.Contains(saved.TokenFile, "sandbar@pve!prov") {
		t.Fatal("token_file must be a PATH, never the token value itself")
	}
	if saved.Host != "pve.example.com" || saved.Node != "pve1" || saved.Pool != "sandbar" ||
		saved.Storage != "local-lvm" || saved.Bridge != "vmbr0" || saved.CAFile != "/etc/sandbar/pve-ca.pem" ||
		saved.IdentityPath != p.IdentityPath {
		t.Fatalf("saved profile = %+v, every other field should round-trip unchanged", saved)
	}
	// The optional three must survive a save untouched. They used to have no
	// inputs at all and were carried across from the stored record; now they
	// round-trip through the form itself, and this assertion is what catches
	// the failure mode that swap introduced — a prefill or a read-back missed
	// on ONE of them silently rewrites the field to "" on the next save, which
	// reads to the provider as "use the default", not as "unchanged".
	if saved.User != p.User || saved.ImageStorage != p.ImageStorage || saved.BaseImage != p.BaseImage {
		t.Fatalf("saved profile = %+v, want user/image_storage/base_image preserved from %+v", saved, p)
	}
}

// TestProxmoxFormOptionalFieldsAreEditable covers the other half of the
// optional three: not just that an edit preserves them, but that the form can
// actually CHANGE one and CLEAR another. Clearing is the interesting case —
// an empty input must persist as an empty field, so the provider applies its
// own default, rather than the form resolving the default itself and freezing
// today's value into the profile.
func TestProxmoxFormOptionalFieldsAreEditable(t *testing.T) {
	isolateHostState(t)

	p := seedProxmoxProfile(t, "cluster", "pve.example.com", "pve1", "sandbar")
	m := New(provider.Fleet{{Profile: p, Prov: &providerfake.Provider{}}}).(model)
	m = resized(m, 100, 30)
	m.openProfileEditForm(p)

	m.profileInputs[ppUser].SetValue("builder")
	m.profileInputs[ppImageStorage].SetValue("")
	m.profileInputs[ppBaseImage].SetValue("  https://example.invalid/other.qcow2  ")

	next, _ := m.Update(ctrlKey('s'))
	m = next.(model)
	if m.profileFormErr != nil {
		t.Fatalf("the optional fields must not be required: %v", m.profileFormErr)
	}

	saved, ok := m.profileStore.Get(p.ID)
	if !ok {
		t.Fatal("the edited profile should still be in the store")
	}
	if saved.User != "builder" {
		t.Errorf("user = %q, want the edited value %q", saved.User, "builder")
	}
	if saved.ImageStorage != "" {
		t.Errorf("image_storage = %q, want a cleared field so the provider's own default applies", saved.ImageStorage)
	}
	if saved.BaseImage != "https://example.invalid/other.qcow2" {
		t.Errorf("base_image = %q, want the edited value trimmed", saved.BaseImage)
	}
}

// TestProfileFormInfoIsPresentAndMachineIndependent covers the focused-row
// help on two axes.
//
// Every row must HAVE help: the form is the only place several of these
// fields are explained, and a row whose help is empty renders as the block
// simply vanishing when focus lands on it, which reads as a rendering bug.
//
// And no help string may embed anything derived from the environment. The
// honest phrasing for Proxmox's User is this machine's login — exactly what
// the provider defaults to — but a string computed at init lands in every
// golden file and fails on the next machine to run the suite. Failing here
// names the offending string; failing in the goldens says only that the form
// changed.
func TestProfileFormInfoIsPresentAndMachineIndependent(t *testing.T) {
	volatile := map[string]string{
		"the host user":      vm.HostUser(),
		"$USER":              os.Getenv("USER"),
		"$HOME":              os.Getenv("HOME"),
		"the working dir":    mustGetwd(t),
		"the temp directory": os.TempDir(),
	}
	for _, typ := range []profiles.Type{profiles.TypeLocal, profiles.TypeRemoteSSH, profiles.TypeProxmox} {
		m := model{profileFormType: typ}
		slots := m.profileFormSlots()
		if len(slots) == 0 {
			t.Fatalf("%s: the form has no rows at all", typ)
		}
		for i, s := range slots {
			if s.info == "" {
				t.Errorf("%s: row %d (%q) has no help text", typ, i, s.label)
				continue
			}
			for what, v := range volatile {
				if v == "" || v == "/" {
					continue
				}
				if strings.Contains(s.info, v) {
					t.Errorf("%s: help for %q embeds %s (%q) — it must be a constant, or the goldens become machine-specific",
						typ, s.label, what, v)
				}
			}
		}
	}
}

// TestProfileFormInfoTracksFocus proves the help block follows focus rather
// than being pinned to one row: walking the Proxmox form must show each row's
// own text, including the checkbox row, which carries help from a literal
// instead of the ppXxx-indexed table (it has no storage index of its own).
func TestProfileFormInfoTracksFocus(t *testing.T) {
	isolateHostState(t)
	m := New(singleFleet(&providerfake.Provider{}, registry.LocalScope)).(model)
	m = resized(m, 100, 30)
	m.profileFormType = profiles.TypeProxmox
	m.profileInputs = newProfileInputs(profiles.TypeProxmox)
	m.view = viewProfileForm

	slots := m.profileFormSlots()
	wantCheckboxInfo := map[profileCheckbox]string{
		pcInsecure:      proxmoxInsecureInfo,
		pcSkipDiskFlush: skipDiskFlushInfo,
	}
	sawCheckbox := map[profileCheckbox]bool{}
	for i, s := range slots {
		m.profileFormFocus = i
		if got := m.profileFormInfo(); got != s.info {
			t.Errorf("focus on %q shows help %q, want %q", s.label, got, s.info)
		}
		if s.kind == pffCheckbox {
			sawCheckbox[s.check] = true
			if got := m.profileFormInfo(); got != wantCheckboxInfo[s.check] {
				t.Errorf("checkbox %q should show its own help, got %q", s.label, got)
			}
		}
	}
	for c := range wantCheckboxInfo {
		if !sawCheckbox[c] {
			t.Fatalf("the proxmox form is missing checkbox %d, so its help went uncovered", c)
		}
	}

	// Out of range must render nothing rather than panicking: a panic in the
	// view takes the whole TUI down.
	m.profileFormFocus = len(slots)
	if got := m.profileFormInfo(); got != "" {
		t.Errorf("an out-of-range focus should show no help, got %q", got)
	}
	m.profileFormFocus = -1
	if got := m.profileFormInfo(); got != "" {
		t.Errorf("a negative focus should show no help, got %q", got)
	}
}

// TestProfileFormFitsShortTerminals pins the height budget the focused-row
// help is drawn under. The Proxmox form is fourteen rows, and its help block
// wraps to three or four lines on a narrow terminal — enough that at 80x24
// with an error showing, an unbudgeted block pushed the form to 26 lines and
// scrolled the FOOTER off the bottom, taking the only on-screen statement of
// "ctrl+s save" and "esc back" with it.
//
// So the assertion is two-part and in priority order: the view must fit, and
// the footer must survive. Help text is what a short terminal is allowed to
// lose (clampBlockHeight cuts it with an ellipsis); the way out of the form
// is not.
func TestProfileFormFitsShortTerminals(t *testing.T) {
	isolateHostState(t)

	for _, size := range [][2]int{{80, 24}, {100, 30}, {120, 40}} {
		w, h := size[0], size[1]
		for _, typ := range []profiles.Type{profiles.TypeLocal, profiles.TypeRemoteSSH, profiles.TypeProxmox} {
			for _, withErr := range []bool{false, true} {
				m := New(singleFleet(&providerfake.Provider{}, registry.LocalScope)).(model)
				m = resized(m, w, h)
				m.profileFormType = typ
				m.profileInputs = newProfileInputs(typ)
				m.view = viewProfileForm
				if withErr {
					m.profileFormErr = errors.New("identity path is required")
				}

				// Every row, not just the first: the tallest render is whichever
				// field happens to carry the longest help, and that moves as the
				// text is edited.
				for i, s := range m.profileFormSlots() {
					m.profileFormFocus = i
					out := m.profileFormView()
					if got := lipgloss.Height(out); got > h {
						t.Errorf("%dx%d %s err=%v focus=%q: form renders %d lines into a %d-line terminal",
							w, h, typ, withErr, s.label, got, h)
					}
					if !strings.Contains(out, "esc") {
						t.Errorf("%dx%d %s err=%v focus=%q: the footer was pushed off the bottom",
							w, h, typ, withErr, s.label)
					}
					if withErr && !strings.Contains(out, "identity path is required") {
						t.Errorf("%dx%d %s focus=%q: the error was pushed off the bottom",
							w, h, typ, s.label)
					}
				}
			}
		}
	}
}

// TestClampBlockHeightMarksTheCut covers clampBlockHeight's own edges: it is
// what decides whether a truncated help block reads as "there is more" or as
// a sentence that simply stops.
func TestClampBlockHeightMarksTheCut(t *testing.T) {
	style := fieldInfoStyle.Width(40)
	block := style.Render("one two three four five six seven eight nine ten eleven twelve thirteen fourteen")
	full := lipgloss.Height(block)
	if full < 3 {
		t.Fatalf("the fixture needs to wrap to at least 3 lines, got %d", full)
	}

	if got := clampBlockHeight(block, 0, style); got != "" {
		t.Errorf("a zero budget should drop the block entirely, got %q", got)
	}
	if got := clampBlockHeight(block, -1, style); got != "" {
		t.Errorf("a negative budget should drop the block entirely, got %q", got)
	}
	// One line is enough for the ellipsis alone, and that is exactly why it is
	// refused: a lone "…" spends a scarce row saying nothing.
	if got := clampBlockHeight(block, 1, style); got != "" {
		t.Errorf("a one-line budget should drop the block rather than render a bare ellipsis, got %q", got)
	}
	if got := clampBlockHeight(block, full, style); got != block {
		t.Error("a budget that fits should return the block unchanged")
	}
	if got := clampBlockHeight(block, full+5, style); got != block {
		t.Error("a budget larger than the block should return it unchanged")
	}

	cut := clampBlockHeight(block, full-1, style)
	if got := lipgloss.Height(cut); got != full-1 {
		t.Errorf("a clamped block is %d lines, want the budget %d", got, full-1)
	}
	if !strings.Contains(cut, "…") {
		t.Errorf("a clamped block must mark the cut with an ellipsis, got:\n%s", cut)
	}
	// The truncation must not have scribbled over the caller's block: lines is
	// a fresh slice, so the original stays whole for any later reader.
	if lipgloss.Height(block) != full {
		t.Error("clamping mutated the block it was given")
	}
}

func mustGetwd(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return wd
}

// TestProxmoxFormRequiredFieldValidation proves the in-form validation:
// clearing any required field and saving sets profileFormErr, stays on the
// form (does NOT return to the list), and never reaches the store.
//
// Host, node, pool and token_file mirror profiles.validate's Proxmox rule
// (store.go). Identity path, storage and bridge are the form's own additions
// — validate accepts a profile without them, but the layer that creates a VM
// does not, so saving one produces a profile that can never build anything.
// Those three are the cases this test exists for; the first four would be
// caught by the store even if the form let them through.
func TestProxmoxFormRequiredFieldValidation(t *testing.T) {
	isolateHostState(t)

	p := seedProxmoxProfile(t, "cluster", "pve.example.com", "pve1", "sandbar")
	_, scope, err := buildProfileProvider(p)
	if err != nil {
		t.Fatalf("buildProfileProvider: %v", err)
	}
	fleet := provider.Fleet{
		{Profile: profiles.Profile{ID: profiles.LocalProfileID, Type: profiles.TypeLocal, Enabled: true}, Prov: &providerfake.Provider{}, Scope: registry.LocalScope},
		{Profile: p, Prov: &providerfake.Provider{}, Scope: scope},
	}

	for _, missing := range []struct {
		field    string
		inputIdx int
	}{
		{"host", ppHost},
		{"node", ppNode},
		{"pool", ppPool},
		{"token file", ppTokenFile},
		// The three the store does NOT check.
		//
		// identity path: the provider cannot build a guest it can log into
		// without the key sandbar installs via cloud-init.
		{"identity path", ppIdentityPath},
		// storage and bridge: pve.CreateVMOptions rejects either outright
		// (internal/pve/vm.go). Bridge is the subtle one — an omitted bridge
		// does not mean "no network", it gives QEMU user-mode NAT, so the
		// guest boots fine and is simply unreachable over SSH.
		{"storage", ppStorage},
		{"bridge", ppBridge},
	} {
		t.Run(missing.field, func(t *testing.T) {
			m := New(fleet).(model)
			m = resized(m, 100, 30)
			m.openProfileEditForm(p)
			m.profileInputs[missing.inputIdx].SetValue("")

			next, _ := m.submitProfileForm()
			m = next.(model)
			if m.profileFormErr == nil || !strings.Contains(m.profileFormErr.Error(), missing.field) {
				t.Fatalf("clearing %s: error = %v, want it to mention %q", missing.field, m.profileFormErr, missing.field)
			}
			if m.view != viewProfileForm {
				t.Fatalf("an invalid submit must not leave the form, got view %v", m.view)
			}
			if got, _ := m.profileStore.Get(p.ID); got.Host != p.Host || got.Node != p.Node || got.Pool != p.Pool || got.TokenFile != p.TokenFile {
				t.Fatalf("a rejected submit must not have persisted, got %+v", got)
			}
		})
	}
}

// TestProxmoxRequiredHelpMatchesValidation ties the two halves of "required"
// together. Each row's help opens with "Required." or "Optional.", and the
// required-field table in submitProfileForm decides which blanks are actually
// refused — two hand-maintained lists that a reader has every reason to trust
// as one. A row whose help says "Required." but saves blank is a promise the
// form does not keep; a row that says "Optional." and then refuses to save is
// worse, since the error names a field the user was told to leave alone.
//
// So this drives the real submit path once per row, with that row (and only
// that row) cleared, and asserts the outcome the help advertises.
func TestProxmoxRequiredHelpMatchesValidation(t *testing.T) {
	isolateHostState(t)
	seed := seedProxmoxProfile(t, "cluster", "pve.example.com", "pve1", "sandbar")

	// Fill in the fields seedProxmoxProfile deliberately leaves empty, so the
	// ONLY blank in each run below is the row under test.
	full := seed
	full.CAFile = "/etc/sandbar/pve-ca.pem"
	full.ImageStorage = "nfs-images"
	full.BaseImage = "https://example.invalid/golden.qcow2"
	full.User = "dev"

	for i, s := range (model{profileFormType: profiles.TypeProxmox}).profileFormSlots() {
		if s.kind == pffCheckbox {
			continue // a checkbox has no blank state to refuse
		}
		wantRequired := strings.HasPrefix(s.info, "Required.")
		if !wantRequired && !strings.HasPrefix(s.info, "Optional.") && !strings.Contains(s.info, "Blank →") {
			t.Errorf("row %d (%q): help must open with Required./Optional. or name its Blank → default, got %q", i, s.label, s.info)
			continue
		}

		t.Run(s.label, func(t *testing.T) {
			m := New(provider.Fleet{{Profile: full, Prov: &providerfake.Provider{}}}).(model)
			m = resized(m, 100, 30)
			if _, err := m.profileStore.Update(full); err != nil {
				t.Fatalf("seed the fully-populated profile: %v", err)
			}
			m.openProfileEditForm(full)
			m.profileInputs[s.inputIdx].SetValue("")

			next, _ := m.submitProfileForm()
			m = next.(model)

			switch {
			case wantRequired && m.profileFormErr == nil:
				t.Fatalf("help for %q says Required., but saving it blank succeeded", s.label)
			case wantRequired && !strings.Contains(m.profileFormErr.Error(), strings.ToLower(s.label)):
				t.Fatalf("clearing %q errored with %v, which does not name the field", s.label, m.profileFormErr)
			case !wantRequired && m.profileFormErr != nil:
				t.Fatalf("help for %q says Optional., but saving it blank failed: %v", s.label, m.profileFormErr)
			}
		})
	}
}

// TestProfileRowTextCoversEveryRuntimeState pins profileRowText's full
// contract: kind/target formatting for Local vs RemoteSSH, the persisted
// enabled/disabled status, and every live runtime state a member can be in
// (or none, for a profile never enabled this session).
func TestProfileRowTextCoversEveryRuntimeState(t *testing.T) {
	local := profiles.Profile{Name: "local", Type: profiles.TypeLocal, Enabled: true}
	if got := profileRowText(local, fleetMember{}, false); !strings.Contains(got, "[Local]") || !strings.Contains(got, "enabled") || strings.Contains(got, "@") {
		t.Fatalf("Local row = %q, want [Local], enabled, no target", got)
	}

	remote := profiles.Profile{Name: "build-host", Type: profiles.TypeRemoteSSH, Enabled: false, Host: "example.com", User: "dev", Port: 22}
	if got := profileRowText(remote, fleetMember{}, false); !strings.Contains(got, "[Remote SSH]") || !strings.Contains(got, "dev@example.com:22") || !strings.Contains(got, "disabled") {
		t.Fatalf("disabled remote row (no member) = %q, want [Remote SSH], target, disabled, and no runtime state", got)
	}

	if got := profileRowText(remote, fleetMember{state: connConnecting}, true); !strings.Contains(got, "connecting…") {
		t.Fatalf("connecting row = %q, want it to mention connecting", got)
	}
	if got := profileRowText(remote, fleetMember{state: connConnected}, true); !strings.Contains(got, "connected") {
		t.Fatalf("connected row = %q, want it to mention connected", got)
	}
	if got := profileRowText(remote, fleetMember{state: connErrored, lastErr: errors.New("boom")}, true); !strings.Contains(got, "error: boom") {
		t.Fatalf("errored row = %q, want it to name the error", got)
	}
	if got := profileRowText(remote, fleetMember{state: connErrored}, true); !strings.Contains(got, "error") || strings.Contains(got, "error:") {
		t.Fatalf("errored row with no captured error = %q, want bare \"error\"", got)
	}
	if got := profileRowText(remote, fleetMember{state: connDisabled}, true); !strings.Contains(got, "disabled") {
		t.Fatalf("disabled-member row = %q, want it to mention disabled", got)
	}
}

// TestProfileTypePickerCreateEntryPoint drives the CREATE entry point
// through real keys: 'n' on the profile management screen must show the
// pre-form type picker listing exactly the two CREATABLE types (Remote SSH,
// Proxmox — never Local, which is permanent and pre-seeded), and selecting
// either one must open the right field form — Proxmox's nine-field set with
// profileFormType == TypeProxmox, or the unchanged pre-existing RemoteSSH
// form. The form itself is covered via the edit path (see
// TestProxmoxEditFormPrefillToggleSave); this test is what proves CREATE
// can reach it too, through the picker rather than by hardcoding a type.
func TestProfileTypePickerCreateEntryPoint(t *testing.T) {
	isolateHostState(t)
	m := New(singleFleet(&providerfake.Provider{}, registry.LocalScope)).(model)
	m = resized(m, 100, 30)

	next, _ := m.Update(runeKey('p'))
	m = next.(model)

	// 'n' opens the picker, not a form.
	next, _ = m.Update(runeKey('n'))
	m = next.(model)
	if m.view != viewProfileTypePicker {
		t.Fatalf("'n' should open the type picker, got view %v", m.view)
	}
	view := m.profileTypePickerView()
	if !strings.Contains(view, "Remote SSH") || !strings.Contains(view, "Proxmox") {
		t.Fatalf("picker should list Remote SSH and Proxmox:\n%s", view)
	}
	if strings.Contains(view, "Local") {
		t.Fatalf("picker must NOT offer Local (permanent, pre-seeded, never creatable):\n%s", view)
	}
	if len(creatableProfileTypes) != 2 {
		t.Fatalf("creatableProfileTypes = %v, want exactly Remote SSH and Proxmox", creatableProfileTypes)
	}

	// esc from the picker backs all the way out to the profile list.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(model)
	if m.view != viewProfiles {
		t.Fatalf("esc from the picker should return to the profile list, got view %v", m.view)
	}

	// Re-open the picker, move the cursor down onto Proxmox, and select it.
	next, _ = m.Update(runeKey('n'))
	m = next.(model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(model)
	if creatableProfileTypes[m.profileTypeCursor] != profiles.TypeProxmox {
		t.Fatalf("moving down once should land the cursor on Proxmox, got %v", creatableProfileTypes[m.profileTypeCursor])
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if m.view != viewProfileForm || m.profileFormID != "" {
		t.Fatalf("selecting a type should open a blank create form, view=%v id=%q", m.view, m.profileFormID)
	}
	if m.profileFormType != profiles.TypeProxmox {
		t.Fatalf("profileFormType = %v, want TypeProxmox", m.profileFormType)
	}
	if len(m.profileInputs) != len(proxmoxFieldLabels) {
		t.Fatalf("selecting Proxmox should build the Proxmox field set (%d fields), got %d", len(proxmoxFieldLabels), len(m.profileInputs))
	}
	formView := m.profileFormView()
	for _, label := range proxmoxFieldLabels {
		if !strings.Contains(formView, label) {
			t.Errorf("Proxmox form should show field %q:\n%s", label, formView)
		}
	}
	if !strings.Contains(formView, "Insecure") {
		t.Errorf("Proxmox form should show the Insecure checkbox:\n%s", formView)
	}

	// esc from the field form backs out to the profile list (matching the
	// existing form's back behaviour — see updateProfileForm).
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(model)
	if m.view != viewProfiles {
		t.Fatalf("esc from the field form should return to the profile list, got view %v", m.view)
	}

	// Selecting Remote SSH (the picker's first/default entry) yields the
	// unchanged pre-existing form.
	next, _ = m.Update(runeKey('n'))
	m = next.(model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(model)
	if m.profileFormType != profiles.TypeRemoteSSH {
		t.Fatalf("selecting Remote SSH: profileFormType = %v, want TypeRemoteSSH", m.profileFormType)
	}
	if len(m.profileInputs) != len(profileFieldLabels) {
		t.Fatalf("selecting Remote SSH should build the RemoteSSH field set (%d fields), got %d", len(profileFieldLabels), len(m.profileInputs))
	}
}
