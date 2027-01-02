package activity

import (
	"context"
	"os/exec"
	"time"
)

func webDemand() bool {
	// Numeric, untruncated TCP endpoints only. No name lookups, verbose
	// process columns, shell, or inherited environment.
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/netstat", "-nW", "-p", "tcp")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return false
	}
	if cmd.Start() != nil {
		out.Close()
		return false
	}
	found := webRows(out, netstatWebRow)
	out.Close()
	err = cmd.Wait()
	return found.allowed() && err == nil && ctx.Err() == nil
}
