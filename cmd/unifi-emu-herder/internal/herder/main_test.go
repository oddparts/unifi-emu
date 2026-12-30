//go:build !integration

package herder

import (
	"context"
	"os"
	"testing"
)

// TestMain keeps tests with a fake daemon away from this machine's registry
// logins; the tests about logins opt back in through dockerLogin.
func TestMain(m *testing.M) {
	resolveLogin = func(context.Context, string) (registryLogin, error) { return registryLogin{}, nil }
	os.Exit(m.Run())
}
