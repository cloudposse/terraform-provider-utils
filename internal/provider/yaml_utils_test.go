package provider

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/cloudposse/atmos/pkg/function/yamlsource"
)

const (
	yamlFunctionsFixture  = "testdata/yaml-functions"
	yamlFunctionsEnvVar   = "TEST_PROVIDER_YAML_FUNCTION_VALUE"
	yamlFunctionsEnvValue = "value-from-env"
	// The prefix of the internal strings Atmos uses to carry explicit
	// YAML function tags through its pipeline. It must never reach the provider's output.
	yamlSourceMarker = "atmos-yaml-source"
)

// yamlFunctionsFixturePaths returns the absolute path of the fixture and of its stacks directory.
func yamlFunctionsFixturePaths(t *testing.T) (string, string) {
	t.Helper()
	base, err := filepath.Abs(yamlFunctionsFixture)
	require.NoError(t, err)
	return base, filepath.Join(base, "stacks")
}

// readDataSource runs a data source's read function and returns its `output` attribute.
func readDataSource(
	t *testing.T,
	resource *schema.Resource,
	read schema.ReadContextFunc,
	attributes map[string]any,
) any {
	t.Helper()
	d := resource.TestResourceData()
	for key, value := range attributes {
		require.NoError(t, d.Set(key, value), "setting %q", key)
	}
	diags := read(context.Background(), d, nil)
	require.False(t, diags.HasError(), "unexpected diagnostics: %v", diags)
	return d.Get("output")
}

// requireNoYAMLFunctionTags fails if the YAML document holds a tag Terraform's yamldecode() rejects.
func requireNoYAMLFunctionTags(t *testing.T, document string) {
	t.Helper()
	var root yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(document), &root))
	var walk func(*yaml.Node)
	walk = func(node *yaml.Node) {
		require.False(t, isYAMLFunctionTag(node.Tag), "unexpected tag %q on %q (line %d)", node.Tag, node.Value, node.Line)
		for _, child := range node.Content {
			walk(child)
		}
	}
	walk(&root)
}

// lookup walks a decoded YAML document along keys.
func lookup(t *testing.T, data map[string]any, keys ...string) any {
	t.Helper()
	var current any = data
	for _, key := range keys {
		m, ok := current.(map[string]any)
		require.True(t, ok, "expected a map at %q, got %T", key, current)
		current, ok = m[key]
		require.True(t, ok, "missing key %q", key)
	}
	return current
}

func decodeYAML(t *testing.T, document string) map[string]any {
	t.Helper()
	var data map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(document), &data))
	return data
}

func TestFlattenYAMLFunctionTags(t *testing.T) {
	transported := yamlsource.Source{Tag: "!env", Argument: "STAGE"}.Encode()

	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "scalar tag",
			input:    "a: !env \"STAGE\"\n",
			expected: "a: '!env STAGE'\n",
		},
		{
			name:     "tag with a multi-word argument",
			input:    "a: !terraform.output \"vpc vpc_id\"\n",
			expected: "a: '!terraform.output vpc vpc_id'\n",
		},
		{
			name:     "tag without an argument",
			input:    "a: !repo-root\n",
			expected: "a: '!repo-root'\n",
		},
		{
			name:     "tag with a sequence argument",
			input:    "a: !ci.labels [team-a, team-b]\n",
			expected: "a: '!ci.labels [team-a, team-b]'\n",
		},
		{
			name:     "nested tags in maps and lists",
			input:    "a:\n  b:\n    - !env \"ONE\"\n    - plain\n  c: !template \"{{ .stack }}\"\n",
			expected: "a:\n  b:\n    - '!env ONE'\n    - plain\n  c: '!template {{ .stack }}'\n",
		},
		{
			name:     "transported function inside a larger string",
			input:    "a: \"prefix-" + transported + "-suffix\"\n",
			expected: "a: \"prefix-!env STAGE-suffix\"\n",
		},
		{
			name:     "document without tags is returned unchanged",
			input:    "a:    1\nb: '!env QUOTED'\nc: !!str 42\n",
			expected: "a:    1\nb: '!env QUOTED'\nc: !!str 42\n",
		},
		{
			name:     "empty document",
			input:    "",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actual, err := flattenYAMLFunctionTags(tt.input)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, actual)
			requireNoYAMLFunctionTags(t, actual)
		})
	}
}

func TestFlattenYAMLFunctionTagsInvalidYAML(t *testing.T) {
	_, err := flattenYAMLFunctionTags("a: [unclosed\n")
	assert.Error(t, err)
}

func TestMarshalYAMLOutput(t *testing.T) {
	source := func(tag, argument string) string {
		return yamlsource.Source{Tag: tag, Argument: argument, File: "/abs/path/stack.yaml", Line: 3}.Encode()
	}

	// Values held in a struct, like the `sources` provenance section of a component.
	type provenance struct {
		FinalValue any `yaml:"final_value"`
	}

	input := map[string]any{
		"env":    source("!env", "STAGE"),
		"plain":  "!terraform.output quoted string",
		"number": 42,
		"nested": map[string]any{
			"list":  []any{source("!terraform.output", "vpc vpc_id"), "plain"},
			"empty": source("!repo-root", ""),
		},
		"typed":  map[string]string{"a": source("!template", "{{ .stack }}")},
		"struct": provenance{FinalValue: source("!env", "IN_STRUCT")},
	}

	output, err := marshalYAMLOutput(input)
	require.NoError(t, err)
	assert.NotContains(t, string(output), yamlSourceMarker)
	assert.NotContains(t, string(output), "/abs/path/stack.yaml")
	requireNoYAMLFunctionTags(t, string(output))

	assert.Equal(t, map[string]any{
		"env":    "!env STAGE",
		"plain":  "!terraform.output quoted string",
		"number": 42,
		"nested": map[string]any{
			"list":  []any{"!terraform.output vpc vpc_id", "plain"},
			"empty": "!repo-root",
		},
		"typed":  map[string]any{"a": "!template {{ .stack }}"},
		"struct": map[string]any{"final_value": "!env IN_STRUCT"},
	}, decodeYAML(t, string(output)))
}

// TestMarshalYAMLOutputMatchesYAMLMarshal guards the output of existing configurations: data
// without YAML functions must marshal exactly as yaml.Marshal does.
func TestMarshalYAMLOutputMatchesYAMLMarshal(t *testing.T) {
	data := map[string]any{
		"string":  "value",
		"bang":    "!not-a-function",
		"empty":   "",
		"nil":     nil,
		"bool":    true,
		"int":     42,
		"float":   1.5,
		"numeric": "0123",
		"multi":   "line one\nline two\n",
		"list":    []any{"a", 1, map[string]any{"b": []string{"c"}}},
		"map":     map[string]any{},
		"slice":   []any{},
	}

	expected, err := yaml.Marshal(data)
	require.NoError(t, err)
	actual, err := marshalYAMLOutput(data)
	require.NoError(t, err)
	assert.Equal(t, string(expected), string(actual))
}

func TestDataSourceDeepMergeYAMLWithYAMLFunctions(t *testing.T) {
	output := readDataSource(t, dataSourceDeepMergeYAML(), dataSourceDeepMergeYAMLRead, map[string]any{
		"input": []any{
			"a: !env SOME_VAR\nb: 1\nlist:\n  - !terraform.output vpc vpc_id\n",
			"b: 2\nc: !repo-root\nd: '!template quoted'\n",
		},
	}).(string)

	assert.NotContains(t, output, yamlSourceMarker)
	requireNoYAMLFunctionTags(t, output)
	assert.Equal(t, map[string]any{
		"a":    "!env SOME_VAR",
		"b":    2,
		"c":    "!repo-root",
		"d":    "!template quoted",
		"list": []any{"!terraform.output vpc vpc_id"},
	}, decodeYAML(t, output))
}

func TestDataSourceComponentConfigWithYAMLFunctions(t *testing.T) {
	// Atmos carries YAML function tags as internal markers only under the latest edition (see atmos_edition.go).
	t.Setenv(atmosEditionEnvVar, editionsLatestPin)
	t.Setenv(yamlFunctionsEnvVar, yamlFunctionsEnvValue)
	base, _ := yamlFunctionsFixturePaths(t)

	read := func(component string) map[string]any {
		output := readDataSource(t, dataSourceComponentConfig(), dataSourceComponentConfigRead, map[string]any{
			"component":             component,
			"stack":                 "dev",
			"atmos_cli_config_path": base,
			"atmos_base_path":       base,
			// YAML functions are not evaluated by default; set it explicitly to pin the behavior.
			"process_yaml_functions": false,
		}).(string)
		assert.NotContains(t, output, yamlSourceMarker)
		requireNoYAMLFunctionTags(t, output)
		return decodeYAML(t, output)
	}

	vpc := read("vpc")
	assert.Equal(t, "!env "+yamlFunctionsEnvVar, lookup(t, vpc, "vars", "env_value"))
	assert.Equal(t, "!terraform.output quoted string", lookup(t, vpc, "vars", "quoted_value"))
	// Atmos renders Go templates in the stack manifest before the tag is shown.
	assert.Equal(t, "!template dev", lookup(t, vpc, "vars", "template_value"))

	app := read("app")
	assert.Equal(t, "!terraform.output vpc vpc_id", lookup(t, app, "vars", "vpc_id"))
	assert.Equal(t, "!repo-root", lookup(t, app, "vars", "repo_root"))
}

func TestDataSourceDescribeStacksWithYAMLFunctions(t *testing.T) {
	// Atmos carries YAML function tags as internal markers only under the latest edition (see atmos_edition.go).
	t.Setenv(atmosEditionEnvVar, editionsLatestPin)
	t.Setenv(yamlFunctionsEnvVar, yamlFunctionsEnvValue)
	base, _ := yamlFunctionsFixturePaths(t)

	output := readDataSource(t, dataSourceDescribeStacks(), dataSourceDescribeStacksRead, map[string]any{
		"stack":                 "dev",
		"components":            []any{"vpc"},
		"atmos_cli_config_path": base,
		"atmos_base_path":       base,
	}).(string)

	assert.NotContains(t, output, yamlSourceMarker)
	requireNoYAMLFunctionTags(t, output)

	stacks := decodeYAML(t, output)
	vars := lookup(t, stacks, "dev", "components", "terraform", "vpc", "vars")
	// `describe stacks` evaluates YAML functions.
	assert.Equal(t, yamlFunctionsEnvValue, lookup(t, vars.(map[string]any), "env_value"))
	assert.Equal(t, "!terraform.output quoted string", lookup(t, vars.(map[string]any), "quoted_value"))
}

func TestDataSourceStackConfigYAMLWithYAMLFunctions(t *testing.T) {
	// Atmos carries YAML function tags as internal markers only under the latest edition (see atmos_edition.go).
	t.Setenv(atmosEditionEnvVar, editionsLatestPin)
	base, stacks := yamlFunctionsFixturePaths(t)
	t.Setenv("ATMOS_CLI_CONFIG_PATH", base)
	t.Setenv("ATMOS_BASE_PATH", base)

	output := readDataSource(t, dataSourceStackConfigYAML(), dataSourceStackConfigYAMLRead, map[string]any{
		"input":     []any{filepath.Join(stacks, "dev.yaml")},
		"base_path": stacks,
	}).([]any)
	require.Len(t, output, 1)

	document := output[0].(string)
	assert.NotContains(t, document, yamlSourceMarker)
	// The output is read with Terraform's yamldecode(), which rejects unknown tags.
	requireNoYAMLFunctionTags(t, document)

	config := decodeYAML(t, document)
	assert.Equal(t, "!env "+yamlFunctionsEnvVar, lookup(t, config, "components", "terraform", "vpc", "vars", "env_value"))
	assert.Equal(t, "!template {{ .stack }}", lookup(t, config, "components", "terraform", "vpc", "vars", "template_value"))
	assert.Equal(t, "!terraform.output quoted string", lookup(t, config, "components", "terraform", "vpc", "vars", "quoted_value"))
	assert.Equal(t, "!terraform.output vpc vpc_id", lookup(t, config, "components", "terraform", "app", "vars", "vpc_id"))
	assert.Equal(t, "!repo-root", lookup(t, config, "components", "terraform", "app", "vars", "repo_root"))
}

func TestDataSourceSpaceliftStackConfigWithYAMLFunctions(t *testing.T) {
	// Atmos carries YAML function tags as internal markers only under the latest edition (see atmos_edition.go).
	t.Setenv(atmosEditionEnvVar, editionsLatestPin)
	base, stacks := yamlFunctionsFixturePaths(t)
	t.Setenv("ATMOS_CLI_CONFIG_PATH", base)
	t.Setenv("ATMOS_BASE_PATH", base)

	output := readDataSource(t, dataSourceSpaceliftStackConfig(), dataSourceSpaceliftStackConfigRead, map[string]any{
		"input":                      []any{filepath.Join(stacks, "dev.yaml")},
		"base_path":                  stacks,
		"stack_config_path_template": "stacks/%s.yaml",
	}).(string)

	assert.NotContains(t, output, yamlSourceMarker)
	requireNoYAMLFunctionTags(t, output)

	spaceliftStacks := decodeYAML(t, output)
	assert.Equal(t, "!env "+yamlFunctionsEnvVar, lookup(t, spaceliftStacks, "dev-vpc", "vars", "env_value"))
	assert.Equal(t, "!terraform.output vpc vpc_id", lookup(t, spaceliftStacks, "dev-app", "vars", "vpc_id"))
	assert.Equal(t, "!repo-root", lookup(t, spaceliftStacks, "dev-app", "vars", "repo_root"))

	// `dependencies.components` produces `depends-on:` labels and takes precedence over the
	// deprecated `settings.depends_on` (Atmos v1.235.1).
	var dependsOn []string
	for _, label := range lookup(t, spaceliftStacks, "dev-app", "labels").([]any) {
		if s := label.(string); len(s) > len("depends-on:") && s[:len("depends-on:")] == "depends-on:" {
			dependsOn = append(dependsOn, s)
		}
	}
	assert.Equal(t, []string{"depends-on:dev-vpc"}, dependsOn)
}
