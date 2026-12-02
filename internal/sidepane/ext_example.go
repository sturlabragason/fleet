//go:build extexample

package sidepane

import (
	"context"
	"errors"
	"strings"
	"time"
)

// The public example extension (DESIGN §15 "Extensions"): a view that
// echoes its filter, so public CI compiles and tests the Register seam.
func init() {
	Register(View{Name: "example", Title: "Example", Line: "the example extension's view",
		Defaults: Config{Every: time.Minute},
		Render: func(_ context.Context, r Req) (string, error) {
			return "filter: " + strings.Join(r.Filter, " "), nil
		},
		CheckFilter: func(words []string) error {
			for _, w := range words {
				if !strings.HasPrefix(w, "+") {
					return errors.New("example: filter words start with +")
				}
			}
			return nil
		},
	})
}
