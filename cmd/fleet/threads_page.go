package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/sturlabragason/fleet/internal/logx"
	"github.com/sturlabragason/fleet/internal/threadpage"
)

var cliPageSync = threadpage.Sync

// cmdThreadsPage is fleet threads page: publish the threads page now
// (docs/design/threads-peer-deliver.md "Threads page"), or write it to a dir.
func cmdThreadsPage(args []string) error {
	fs := flag.NewFlagSet("threads page", flag.ContinueOnError)
	out := fs.String("out", "", "write index.html and answer.json to this dir instead of publishing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	v, err := cliThrView(ctx)
	if err != nil {
		return err
	}
	if *out != "" {
		if err := os.MkdirAll(*out, 0o700); err != nil {
			return fmt.Errorf("threads page: %w", err)
		}
		if err := threadpage.Write(ctx, *out, v); err != nil {
			return err
		}
		fmt.Fprintln(cliStdout, *out+"/index.html")
		return nil
	}
	r, err := cliPageSync(ctx, logx.Home(), v, true)
	if err != nil {
		return err
	}
	if r.Applied > 0 || len(r.Dropped) > 0 {
		fmt.Fprintf(cliStdout, "applied %d change(s) from the page's Send; dropped %v\n", r.Applied, r.Dropped)
	}
	fmt.Fprintln(cliStdout, r.URL)
	return nil
}
