package rpmsync

import (
	"context"
	"github.com/afterdarksys/adpm/internal/nativesync"
)

func AcceptConfig(ctx context.Context, db, path string, runner Runner) (string, error) {
	return nativesync.AcceptConfig(ctx, db, path, runner, Backend())
}
