// Package cardview is the shared Go UI layer for a tool card (plan 521, R7):
// the one place below both surfaces that turns a call's versioned card facts
// (pkg/tool's CardFacts) into the display pieces a card is drawn from. It
// imports only the layers below it and never a surface: the TUI and the
// gateway consume it through the tool.StepCardViews interface on their
// process Environment, which the composition root wires to this package's
// StepCards. The copy a card shows is its surface's own; this layer supplies
// the facts-derived pieces every surface words in its own way.
package cardview
