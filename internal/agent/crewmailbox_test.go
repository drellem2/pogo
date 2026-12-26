package agent

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/drellem2/pogo/internal/testsandbox"
)

func crewMailboxRegistry(t *testing.T, boxes MailboxRegistrar) *Registry {
	t.Helper()
	testsandbox.Isolate(t)
	reg, err := NewRegistry(shortSocketDir(t))
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	t.Cleanup(func() { reg.StopAll(2 * time.Second) })
	reg.SetMailboxRegistrar(boxes)
	return reg
}

// TestCrewStartRegistersMailbox: a crew agent is addressable once it has
// started, and again after a restart, so a box removed in between comes back
// (mg-d2342). Spawn and Respawn are the two functions every start path ends in.
func TestCrewStartRegistersMailbox(t *testing.T) {
	boxes := &fakeMailboxRegistrar{}
	reg := crewMailboxRegistry(t, boxes)

	a, err := reg.Spawn(SpawnRequest{Name: "scout", Type: TypeCrew, Command: []string{"true"}})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got := boxes.recorded(); !reflect.DeepEqual(got, []string{"scout"}) {
		t.Fatalf("start registered %v, want [scout]", got)
	}

	<-a.Done()
	if _, err := reg.Respawn("scout"); err != nil {
		t.Fatalf("Respawn: %v", err)
	}
	if got := boxes.recorded(); !reflect.DeepEqual(got, []string{"scout", "scout"}) {
		t.Fatalf("start and restart registered %v, want [scout scout]", got)
	}
}

// A failed registration must not fail the start of a running agent.
func TestCrewStartSurvivesMailboxRegistrationFailure(t *testing.T) {
	boxes := &fakeMailboxRegistrar{err: errors.New("no mg")}
	reg := crewMailboxRegistry(t, boxes)
	if _, err := reg.Spawn(SpawnRequest{Name: "scout", Type: TypeCrew, Command: []string{"cat"}}); err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	if got := boxes.recorded(); len(got) != 1 {
		t.Fatalf("attempted %v, want one attempt", got)
	}
}

// TestRegisterNoticeMailboxesSkipsInvalidNames: a config mistake is not made
// into a mailbox, and it does not cost the other box its registration.
func TestRegisterNoticeMailboxesSkipsInvalidNames(t *testing.T) {
	boxes := &fakeMailboxRegistrar{}
	reg := crewMailboxRegistry(t, boxes)
	reg.RegisterNoticeMailboxes("../lead", "human", "", `"lead" # set by provisioning`, strings.Repeat("x", 25))
	if got := boxes.recorded(); !reflect.DeepEqual(got, []string{"human"}) {
		t.Fatalf("registered %v, want [human]", got)
	}
}
