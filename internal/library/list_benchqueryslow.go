//go:build benchqueryslow

package library

import (
	"context"
	"time"
)

// benchQueryDelay is the one deliberately slowed production call of the
// query-slow control. Only this build tag declares it; an ordinary build has no
// method, no parameter and no mutable delay. It never holds a read snapshot or
// writer lock while waiting.
func (l *Library) benchQueryDelay(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	time.Sleep(25 * time.Millisecond)
	return ctx.Err()
}
