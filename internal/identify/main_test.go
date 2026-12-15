package identify

import (
	"os"
	"os/exec"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

// TestMain runs the package in a prepared owner process, matching the
// other managed-child consumers: the guardian re-executes this binary
// through child.Enter, and the owner must be dumpable-protected before
// any managed probe run verifies. Non-probe tests run in the prepared
// process too.
func TestMain(m *testing.M) {
	if handled, code := child.Enter(os.Args[1:]); handled {
		os.Exit(code)
	}
	if os.Getenv(child.Name) == "1" {
		os.Exit(m.Run())
	}
	if os.Getenv("BOXSET_IDENTIFY_PREPARED") == "1" {
		if err := child.PrepareManagedOwner(); err != nil {
			os.Exit(3)
		}
		os.Exit(m.Run())
	}
	self, err := os.Executable()
	if err != nil {
		os.Exit(3)
	}
	cmd := exec.Command(self, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "BOXSET_IDENTIFY_PREPARED=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		os.Exit(3)
	}
	os.Exit(0)
}
