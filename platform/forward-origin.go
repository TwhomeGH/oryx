package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"time"

	"github.com/ossrs/go-oryx-lib/logger"
)

// O5 of the upstream-fixes contract: a normalize encode cannot be undone, so an operator who needs
// the original must capture the source BEFORE any timeline rewrite. This is an OPT-IN raw copy of
// the source bitstream (-c copy, no filter), one file per program run, with a small retention and a
// disk guard. It is deliberately off by default: an hour of 6Mbps source is ~2.7GB.
const (
	forwardOriginRoot       = serverDataDirectory + "/forward-origin"
	forwardOriginKeep       = 2
	forwardOriginMinFreeGiB = 5.0
)

// forwardOriginDir is the archive directory for one source.
func forwardOriginDir(app, stream string) string {
	return filepath.Join(forwardOriginRoot, fmt.Sprintf("%v_%v", app, stream))
}

// startSourceArchive begins a raw source copy when enabled. Returns a stop function.
func (v *ProgramBus) startSourceArchive(ctx context.Context) (stop func()) {
	if !forwardSlateConfigLoad(ctx).SourceArchive {
		return func() {}
	}

	dir := forwardOriginDir(v.sourceApp, v.sourceStream)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		logger.Wf(ctx, "forward origin archive mkdir %v err %+v", dir, err)
		return func() {}
	}
	if free, err := statfs(serverDataDirectory); err == nil {
		if gib := float64(free.FreeBytes) / (1 << 30); gib < forwardOriginMinFreeGiB {
			logger.Wf(ctx, "forward origin archive skipped, free %.1fGiB < %.1fGiB", gib, forwardOriginMinFreeGiB)
			return func() {}
		}
	}
	pruneForwardOrigin(ctx, dir, forwardOriginKeep-1) // the new file brings the total back to the cap

	file := filepath.Join(dir, time.Now().Format("20060102-150405")+".flv")
	// Copy the source exactly as published: no filter, no -r, no normalize. This is the file an
	// operator can re-run the pipeline on to reproduce a timeline problem.
	args := []string{"-hide_banner", "-loglevel", "error",
		"-rw_timeout", "5000000",
		"-analyzeduration", "2000000", "-probesize", "500000",
		"-i", fmt.Sprintf("http://localhost:%v/%v/%v.flv", forwardProgramHTTPPort, v.sourceApp, v.sourceStream),
		"-c", "copy", "-f", "flv", file,
	}
	runCtx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(runCtx, "ffmpeg", args...)
	if err := cmd.Start(); err != nil {
		cancel()
		logger.Wf(ctx, "forward origin archive start err %+v", err)
		return func() {}
	}
	logger.Tf(ctx, "forward origin archive started, source=%v/%v file=%v", v.sourceApp, v.sourceStream, file)

	return func() {
		cancel()
		_ = cmd.Wait()
		logger.Tf(ctx, "forward origin archive stopped, file=%v", file)
	}
}

// pruneForwardOrigin keeps the newest `keep` files and removes the rest.
func pruneForwardOrigin(ctx context.Context, dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() {
			files = append(files, filepath.Join(dir, e.Name()))
		}
	}
	if len(files) <= keep {
		return
	}
	sort.Strings(files) // names start with a timestamp, so lexical order is chronological
	for _, f := range files[:len(files)-keep] {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			logger.Wf(ctx, "forward origin prune %v err %+v", f, err)
		}
	}
}

// forwardOriginFiles lists retained archives for the diagnostics endpoint.
func forwardOriginFiles(app, stream string) []map[string]interface{} {
	dir := forwardOriginDir(app, stream)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, map[string]interface{}{
			"name": e.Name(), "bytes": info.Size(),
			"modifiedAt": info.ModTime().Format(time.RFC3339),
		})
	}
	return out
}
