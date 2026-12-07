// The optional capability of reporting a plan's remaining allowance, and the
// shape every surface renders.
//
// A subscription that meters requests (the MiniMax M plan does: a rolling short
// window plus a weekly one) reports it here, and a surface that can show a meter
// asks for it. A subscription without the capability shows its account alone,
// which is why this is a separate interface and not a method on Subscription:
// nothing has to answer a question it has no answer to.
package subscription

import (
	"context"
	"time"
)

// UsageWindowKind names one allowance a plan meters. The surfaces word them
// ("5h" for the rolling window, "week" for the weekly one).
type UsageWindowKind string

const (
	// UsageInterval is the rolling window (five hours on the M plan today).
	UsageInterval UsageWindowKind = "interval"
	// UsageWeekly is the weekly window, which refills on its own schedule.
	UsageWeekly UsageWindowKind = "weekly"
)

// UsageWindow is one window's state: the share left, whether the window is
// unlimited on this plan, and when it refills. A vendor that published no
// percentage leaves RemainingPercent nil rather than inventing one.
type UsageWindow struct {
	Kind             UsageWindowKind
	RemainingPercent *int
	Unlimited        bool
	ResetsAt         time.Time
}

// Usage is a plan's remaining allowance. Model names the entry the numbers came
// from when the vendor meters per model family; "" when it does not say.
type Usage struct {
	Model   string
	Windows []UsageWindow
}

// UsageReader is the optional capability of reporting the stored sign-in's
// remaining allowance. found is false when this machine holds no usable login,
// which is not an error; err reports a vendor that answered badly, and a surface
// that cannot show a meter still shows the account.
type UsageReader interface {
	Usage(ctx context.Context, env Env) (usage Usage, found bool, err error)
}
