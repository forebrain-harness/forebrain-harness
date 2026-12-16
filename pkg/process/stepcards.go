// The facts-first card renderer a process hosts (plan 521C): the
// composition/injection slot only. The interface lives with its consumers in
// pkg/tool (StepCardViews — the surfaces here define it, the doctrine says);
// its implementation lives in pkg/cardview, which this package deliberately
// does not import: the composition root's dependency set is a ratcheted
// ceiling, and the renderer reaches the environment as an injected value from
// the process's own composition edge (cmd, the app server), the same way
// every other capability the surfaces consume arrives here.
package process

import (
	"github.com/forebrain-harness/forebrain-harness/pkg/tool"
)

// StepCards is the card renderer this process composes with: the
// tool.StepCardViews implementation the surfaces read through their existing
// process dependency. Nil in a process assembled without one — a test, or a
// wiring that predates the injection — and every consumer then renders
// through the legacy producers, which stay until 521E removes them.
func (e *Environment) StepCards() tool.StepCardViews {
	if e == nil {
		return nil
	}
	return e.stepCards
}

// setStepCards installs the injected renderer. Open calls it with the
// option's value; hand-built environments keep it nil unless they install
// one.
func (e *Environment) setStepCards(cards tool.StepCardViews) {
	e.stepCards = cards
}
