package rex

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/odyssey/agenc/internal/config"
)

// rexCallTimeout bounds every call AgenC makes to the rex CLI, so a wedged
// rex server surfaces as a named error instead of a hang. Variables, not
// constants, so tests can shorten them.
var rexCallTimeout = 30 * time.Second

// rexWaitDelay is how long after the deadline kills rex we wait for its output
// pipes to close before giving up on them. Without it, a grandchild that
// inherited stdout would keep the call blocked past the deadline.
var rexWaitDelay = 2 * time.Second

// rexSessionEnvVar names the session the rex CLI acts in, as REX_BLOCK names
// the block.
const rexSessionEnvVar = "REX_SESSION"

// runRex runs the rex CLI with args and returns its stdout. A nil stdin means
// no stdin. The call is cut off after rexCallTimeout; the error then names the
// arguments and wraps context.DeadlineExceeded. On a non-zero exit the error
// carries rex's stderr.
func runRex(stdin []byte, args ...string) ([]byte, error) {
	return runRexWithEnv(nil, stdin, args...)
}

// runRexFromNoTab is runRex without the variables that place the caller in a
// Rex tab. The rex CLI looks a block ID up only in the session those variables
// name, so a server started from a tab, which inherits them, could not find
// blocks in any other session, the pool included.
func runRexFromNoTab(stdin []byte, args ...string) ([]byte, error) {
	return runRexWithEnv(withoutRexTab(os.Environ()), stdin, args...)
}

// withoutRexTab returns environ minus the variables that name a Rex tab or
// session. REX_SERVER and the rest, which say which Rex server to use, stay.
func withoutRexTab(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == config.RexBlockEnvVar || name == rexSessionEnvVar
	})
}

// runRexWithEnv is runRex with an explicit environment; nil inherits this
// process's own.
func runRexWithEnv(env []string, stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), rexCallTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "rex", args...)
	cmd.Env = env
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
