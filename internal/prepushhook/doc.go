// Package prepushhook holds the tests for hooks/pre-push, the tracked hook that
// runs the box-local public-mirror word scan over the commits being pushed and
// refuses the push on a hit (mg-13ba5).
//
// The hook itself is shell and lives in hooks/. It carries no word list and no
// matching of its own: it locates the box-local scanner and invokes it through
// the refinery's extra-gate interface (POGO_GATE_BASE / POGO_GATE_HEAD). The
// tests therefore install a STUB scanner in a throwaway POGO_HOME, keyed on a
// token that exists only in this test, and drive real `git push`es into a
// local bare remote. Nothing here can reach a network remote or read the real
// list.
package prepushhook
