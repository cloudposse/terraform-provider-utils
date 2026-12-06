package provider

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	editionsFixture     = "testdata/editions"
	editionsEnvVar      = "TEST_PROVIDER_EDITION_VALUE"
	editionsEnvValue    = "value-from-env"
	editionsLatestPin   = "2026-12-06"
	editionsQuotedValue = "!env " + editionsEnvVar
)

// editionsFixturePaths returns the absolute base path of the fixture and the directory of the requested atmos.yaml.
func editionsFixturePaths(t *testing.T, config string) (string, string) {
	t.Helper()
	base, err := filepath.Abs(editionsFixture)
	require.NoError(t, err)
	return base, filepath.Join(base, config)
}

// unsetEditionEnv unsets ATMOS_EDITION for the duration of the test.
func unsetEditionEnv(t *testing.T) {
	t.Helper()
	t.Setenv(atmosEditionEnvVar, "") // Registers the restore of the original value.
	require.NoError(t, os.Unsetenv(atmosEditionEnvVar))
}

// requireEditionEnvUnchanged fails if ATMOS_EDITION is no longer in the expected state after a data source read.
func requireEditionEnvUnchanged(t *testing.T, expected string, expectedSet bool) {
	t.Helper()
	value, set := os.LookupEnv(atmosEditionEnvVar)
	require.Equal(t, expectedSet, set, "ATMOS_EDITION set state")
	require.Equal(t, expected, value, "ATMOS_EDITION value")
}

func readComponentConfigVars(t *testing.T, config string) map[string]any {
	t.Helper()
	base, cliConfigPath := editionsFixturePaths(t, config)
	output := readDataSource(t, dataSourceComponentConfig(), dataSourceComponentConfigRead, map[string]any{
		"component":              "app",
		"stack":                  "dev",
		"atmos_cli_config_path":  cliConfigPath,
		"atmos_base_path":        base,
		"process_yaml_functions": true,
	}).(string)
	return lookup(t, decodeYAML(t, output), "vars").(map[string]any)
}

func readDescribeStacksVars(t *testing.T, config string) map[string]any {
	t.Helper()
	base, cliConfigPath := editionsFixturePaths(t, config)
	output := readDataSource(t, dataSourceDescribeStacks(), dataSourceDescribeStacksRead, map[string]any{
		"atmos_cli_config_path": cliConfigPath,
		"atmos_base_path":       base,
	}).(string)
	return lookup(t, decodeYAML(t, output), "dev", "components", "terraform", "app", "vars").(map[string]any)
}

// The defaults of Atmos v1.227.0 (provider v2.7.0): templates are not processed unless atmos.yaml enables them, and
// quoted YAML function strings are evaluated.
var compatEditionVars = map[string]any{
	"stage":               "dev",
	"tagged_env":          editionsEnvValue,
	"quoted_env":          editionsEnvValue,
	"stack_template":      "{{ .vars.stage }}-app",
	"downstream_template": "{{ .Values.image }}",
}

// The latest Atmos defaults: templates are processed by default, and only explicit YAML function tags are evaluated.
var latestEditionVars = map[string]any{
	"stage":               "dev",
	"tagged_env":          editionsEnvValue,
	"quoted_env":          editionsQuotedValue,
	"stack_template":      "dev-app",
	"downstream_template": "<no value>",
}

func TestCompatAtmosEditionForUnpinnedProject(t *testing.T) {
	t.Setenv(editionsEnvVar, editionsEnvValue)
	unsetEditionEnv(t)

	assert.Equal(t, compatEditionVars, readComponentConfigVars(t, "unpinned"))
	requireEditionEnvUnchanged(t, "", false)

	assert.Equal(t, compatEditionVars, readDescribeStacksVars(t, "unpinned"))
	requireEditionEnvUnchanged(t, "", false)
}

func TestCompatAtmosEditionRespectsPinInAtmosYAML(t *testing.T) {
	t.Setenv(editionsEnvVar, editionsEnvValue)
	unsetEditionEnv(t)

	assert.Equal(t, latestEditionVars, readComponentConfigVars(t, "pinned"))
	requireEditionEnvUnchanged(t, "", false)

	assert.Equal(t, latestEditionVars, readDescribeStacksVars(t, "pinned"))
	requireEditionEnvUnchanged(t, "", false)
}

func TestCompatAtmosEditionRespectsEnvVar(t *testing.T) {
	t.Setenv(editionsEnvVar, editionsEnvValue)
	t.Setenv(atmosEditionEnvVar, editionsLatestPin)

	assert.Equal(t, latestEditionVars, readComponentConfigVars(t, "unpinned"))
	requireEditionEnvUnchanged(t, editionsLatestPin, true)

	assert.Equal(t, latestEditionVars, readDescribeStacksVars(t, "unpinned"))
	requireEditionEnvUnchanged(t, editionsLatestPin, true)
}

func TestCompatAtmosEditionEnvVarPinsAnOlderEdition(t *testing.T) {
	t.Setenv(editionsEnvVar, editionsEnvValue)
	// ATMOS_EDITION takes precedence over `edition` in atmos.yaml.
	t.Setenv(atmosEditionEnvVar, compatAtmosEdition)

	assert.Equal(t, compatEditionVars, readComponentConfigVars(t, "pinned"))
	requireEditionEnvUnchanged(t, compatAtmosEdition, true)
}

func TestCompatAtmosEditionStackConfigAndSpacelift(t *testing.T) {
	t.Setenv(editionsEnvVar, editionsEnvValue)
	unsetEditionEnv(t)
	base, cliConfigPath := editionsFixturePaths(t, "unpinned")
	t.Setenv("ATMOS_CLI_CONFIG_PATH", cliConfigPath)
	t.Setenv("ATMOS_BASE_PATH", base)
	stacks := filepath.Join(base, "stacks")

	stackConfigs := readDataSource(t, dataSourceStackConfigYAML(), dataSourceStackConfigYAMLRead, map[string]any{
		"input":     []any{filepath.Join(stacks, "dev.yaml")},
		"base_path": stacks,
	}).([]any)
	require.Len(t, stackConfigs, 1)
	requireNoYAMLFunctionTags(t, stackConfigs[0].(string))
	stackVars := lookup(t, decodeYAML(t, stackConfigs[0].(string)), "components", "terraform", "app", "vars").(map[string]any)
	assert.Equal(t, editionsQuotedValue, stackVars["tagged_env"])
	assert.Equal(t, "{{ .vars.stage }}-app", stackVars["stack_template"])
	requireEditionEnvUnchanged(t, "", false)

	spacelift := readDataSource(t, dataSourceSpaceliftStackConfig(), dataSourceSpaceliftStackConfigRead, map[string]any{
		"input":                      []any{filepath.Join(stacks, "dev.yaml")},
		"base_path":                  stacks,
		"stack_config_path_template": "stacks/%s.yaml",
	}).(string)
	requireNoYAMLFunctionTags(t, spacelift)
	assert.Equal(t, editionsQuotedValue, lookup(t, decodeYAML(t, spacelift), "dev-app", "vars", "tagged_env"))
	requireEditionEnvUnchanged(t, "", false)
}

func TestApplyCompatAtmosEditionRestoresEmptyValue(t *testing.T) {
	_, cliConfigPath := editionsFixturePaths(t, "unpinned")
	// An empty ATMOS_EDITION selects no edition: the compatibility edition applies, and the empty value is restored.
	t.Setenv(atmosEditionEnvVar, "")

	restore := applyCompatAtmosEdition(cliConfigPath, "")
	requireEditionEnvUnchanged(t, compatAtmosEdition, true)
	restore()
	requireEditionEnvUnchanged(t, "", true)
}

func TestCompatAtmosEditionUnevaluatedFunctions(t *testing.T) {
	t.Setenv(editionsEnvVar, editionsEnvValue)
	unsetEditionEnv(t)
	base, cliConfigPath := editionsFixturePaths(t, "unpinned")

	output := readDataSource(t, dataSourceComponentConfig(), dataSourceComponentConfigRead, map[string]any{
		"component":              "app",
		"stack":                  "dev",
		"atmos_cli_config_path":  cliConfigPath,
		"atmos_base_path":        base,
		"process_yaml_functions": false,
	}).(string)

	assert.NotContains(t, output, yamlSourceMarker)
	vars := lookup(t, decodeYAML(t, output), "vars").(map[string]any)
	assert.Equal(t, editionsQuotedValue, vars["tagged_env"])
	assert.Equal(t, editionsQuotedValue, vars["quoted_env"])
	assert.Equal(t, "{{ .vars.stage }}-app", vars["stack_template"])
	requireEditionEnvUnchanged(t, "", false)
}
