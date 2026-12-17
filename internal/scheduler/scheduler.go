package scheduler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var (
	secondsParser  = cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	standardParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
)

// Parse parses a CRONTAB expression supporting:
//   - Descriptors (e.g., "@every 10m", "@hourly")
//   - Standard 5-field cron ("*/10 * * * *")
//   - 6-field cron with seconds ("0 */10 * * * *")
//   - 7-field supercronic format ("0 */10 * * * * * unlock")
//
// An optional trailing "unlock" (or "/usr/local/bin/unlock") command token is
// stripped for drop-in compatibility with ThorpeJosh/truenas-zfs-unlock.
func Parse(expr string) (cron.Schedule, error) {
	fields := strings.Fields(expr)
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty cron expression")
	}

	// Strip optional trailing command token from supercronic-style CRONTAB lines.
	last := fields[len(fields)-1]
	if last == "unlock" || last == "/usr/local/bin/unlock" {
		fields = fields[:len(fields)-1]
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("missing schedule before command in %q", expr)
	}

	if strings.HasPrefix(fields[0], "@") {
		return standardParser.Parse(strings.Join(fields, " "))
	}

	switch len(fields) {
	case 5:
		return standardParser.Parse(strings.Join(fields, " "))
	case 6:
		return secondsParser.Parse(strings.Join(fields, " "))
	case 7:
		if fields[6] != "*" {
			return nil, fmt.Errorf("unsupported non-wildcard year field %q in %q", fields[6], expr)
		}
		return secondsParser.Parse(strings.Join(fields[:6], " "))
	default:
		return nil, fmt.Errorf("invalid cron expression %q: expected 5, 6, or 7 fields, got %d", expr, len(fields))
	}
}

// Run executes fn according to expr in the given timezone until ctx is canceled.
// Overlapping runs are skipped if a previous execution is still in progress.
func Run(ctx context.Context, expr string, loc *time.Location, fn func(context.Context)) error {
	sched, err := Parse(expr)
	if err != nil {
		return err
	}
	if loc == nil {
		loc = time.UTC
	}

	c := cron.New(
		cron.WithLocation(loc),
		cron.WithChain(cron.SkipIfStillRunning(cron.DiscardLogger)),
	)
	c.Schedule(sched, cron.FuncJob(func() {
		fn(ctx)
	}))

	c.Start()
	<-ctx.Done()
	stopCtx := c.Stop()
	<-stopCtx.Done()
	return nil
}
