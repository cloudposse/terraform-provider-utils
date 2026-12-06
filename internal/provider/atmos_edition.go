package provider

import (
	"os"
	"strings"

	cfg "github.com/cloudposse/atmos/pkg/config"
	atmosSchema "github.com/cloudposse/atmos/pkg/schema"
)

const (
	// The environment variable that selects the Atmos edition. It takes precedence over `edition` in atmos.yaml.
	atmosEditionEnvVar = "ATMOS_EDITION"

	// The Atmos edition the provider applies when a project does not pin one.
	//
	// Atmos editions (https://atmos.tools) let a project pin the defaults Atmos used on a date. A project without a
	// pin gets the latest defaults, which changed between Atmos v1.227.0 (provider v2.7.0) and v1.235.1: for example,
	// Go templates are processed when atmos.yaml does not configure them, and quoted YAML function strings such as
	// "!env FOO" are no longer evaluated. To keep the output of existing configurations unchanged within the 2.x
	// release line, the provider pins unpinned projects to the release date of Atmos v1.227.0. A project opts in to
	// newer defaults by setting `edition` in atmos.yaml or the ATMOS_EDITION environment variable.
	compatAtmosEdition = "2026-08-26"
)

// applyCompatAtmosEdition pins the Atmos edition to compatAtmosEdition for the Atmos calls that follow, unless the
// project already selects an edition (the ATMOS_EDITION environment variable, or `edition` in atmos.yaml).
//
// It returns a function that restores the environment. The caller must hold atmosMu from this call until the
// returned function has run, because the edition is passed to Atmos through the process environment.
func applyCompatAtmosEdition(atmosCliConfigPath, atmosBasePath string) (restore func()) {
	noop := func() {}

	previous, wasSet := os.LookupEnv(atmosEditionEnvVar)
	if strings.TrimSpace(previous) != "" {
		return noop
	}

	// A configuration that cannot be loaded fails the Atmos call that follows as well, so only a successfully loaded
	// configuration with an explicit pin opts out of the compatibility edition.
	atmosConfig, err := cfg.InitCliConfig(atmosSchema.ConfigAndStacksInfo{
		AtmosCliConfigPath: atmosCliConfigPath,
		AtmosBasePath:      atmosBasePath,
	}, false)
	if err == nil && strings.TrimSpace(atmosConfig.Edition) != "" {
		return noop
	}

	if err := os.Setenv(atmosEditionEnvVar, compatAtmosEdition); err != nil {
		return noop
	}

	return func() {
		if wasSet {
			_ = os.Setenv(atmosEditionEnvVar, previous)
			return
		}
		_ = os.Unsetenv(atmosEditionEnvVar)
	}
}
