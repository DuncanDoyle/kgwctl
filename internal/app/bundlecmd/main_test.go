// Package bundlecmd_test tests the bundle command through the root command.
package bundlecmd_test

import (
	"os"
	"testing"

	"github.com/DuncanDoyle/kgwctl/internal/testenv"
)

func TestMain(m *testing.M) { os.Exit(testenv.Run(m)) }
