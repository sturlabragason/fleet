package fleet

import (
	"context"
	"errors"
	"time"

	"github.com/sturlabragason/fleet/internal/companion"
	"github.com/sturlabragason/fleet/internal/deck"
	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/pages"
)

// pagesEvery is how often the resident poll looks for decision-page
// answers nobody took (ADR-163) and follows up the open ones (ADR-268).
const pagesEvery = time.Minute

// watchPages starts a background look for untaken decision-page answers at
// most once a pagesEvery, never two at once: the artifact host is a network
// call and must not stall the poll.
func (f *Fleet) watchPages(now time.Time) {
	if now.Sub(f.pagesAt) < pagesEvery || !f.pagesBusy.CompareAndSwap(false, true) {
		return
	}
	f.pagesAt = now
	go func() {
		defer f.pagesBusy.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if st, err := deck.Load(f.Home); err == nil && len(st.Keys) > 0 {
			if err := f.TakeDeckPage(ctx, now); err != nil {
				logx.For("deck").Warn("deck page answer not fully handed on", "err", err)
			}
		}
		as, err := pages.Poll(ctx, f.Home, now)
		var ce *companion.Error
		if err != nil && !errors.As(err, &ce) {
			logx.For("pages").Warn("decision pages not fully read", "err", err)
		}
		f.takeAnswers(ctx, as, now)
		f.followUp(ctx, now)
	}()
}
