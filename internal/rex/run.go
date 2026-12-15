package rex

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// rexCallTimeout bounds every call AgenC makes to the rex CLI, so a wedged
// rex server surfaces as a named error instead of a hang. Variables, not
// constants, so tests can shorten them.
var rexCallTimeout = 30 * time.Second

// rexWaitDelay is how long after the deadline kills rex we wait for its output
// pipes to close before giving up on them. Without it, a grandchild that
// inherited stdout would keep the call blocked past the deadline.
var rexWaitDelay = 2 * time.Second

// runRex runs the rex CLI with args and returns its stdout. A nil stdin means
// no stdin. The call is cut off after rexCallTimeout; the error then names the
// arguments and wraps context.DeadlineExceeded. On a non-zero exit the error
// carries rex's stderr.
func runRex(stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), rexCallTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "rex", args...)
	cmd.WaitDelay = rexWaitDelay
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := outputWithStderr(cmd)
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("rex %s did not finish within %s: %w", strings.Join(args, " "), rexCallTimeout, context.DeadlineExceeded)
	}
	return out, err
}

// outputWithStderr runs cmd and returns its stdout. On a non-zero exit the
// returned error includes the trimmed stderr, which is where rex says why it
// failed; exec's own error would read only "exit status 1".
func outputWithStderr(cmd *exec.Cmd) ([]byte, error) {
	out, err := cmd.Output()
	if exitErr, ok := err.(*exec.ExitError); ok {
		if stderr := strings.TrimSpace(string(exitErr.Stderr)); stderr != "" {
			return out, fmt.Errorf("%w: %s", err, stderr)
		}
	}
	return out, err
}
