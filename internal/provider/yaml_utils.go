package provider

import (
	"bytes"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/cloudposse/atmos/pkg/function/yamlsource"
	u "github.com/cloudposse/atmos/pkg/utils"
)

// yamlOutputIndent matches the indentation Atmos uses when it serializes stack configs.
const yamlOutputIndent = 2

// YAMLSliceOfInterfaceToSliceOfMaps takes a slice of interfaces as input and returns a slice of map[any]any.
func YAMLSliceOfInterfaceToSliceOfMaps(input []any) ([]map[string]any, error) {
	output := make([]map[string]any, 0)
	for _, current := range input {
		// Apply YAMLToMap only if string is passed
		if currentYaml, ok := current.(string); ok {
			data, err := u.UnmarshalYAML[map[string]any](currentYaml)
			if err != nil {
				return nil, err
			}
			output = append(output, data)
		}
	}
	return output, nil
}

// marshalYAMLOutput marshals data to YAML for a data source's output, converting unevaluated
// Atmos YAML functions (such as a value written as `!env FOO` or `!terraform.output vpc vpc_id`)
// to plain strings of the form "!env FOO".
//
// Since Atmos v1.234.0 (edition 2026-10-20), the Atmos YAML parser carries explicit YAML function tags through the
// configuration pipeline as process-local transport strings. They embed a random per-process ID and
// the absolute path of the source file, so marshaling them as-is would produce non-deterministic
// output (a perpetual diff in Terraform) and leak local paths. Plain strings are what the provider
// emitted before, and what Terraform's yamldecode() can read.
//
// The conversion runs on the encoded YAML tree rather than on data, so it also reaches values held
// in structs (such as the `sources` provenance section of a component).
func marshalYAMLOutput(data any) ([]byte, error) {
	var node yaml.Node
	if err := node.Encode(data); err != nil {
		return nil, err
	}
	if _, err := flattenYAMLFunctionTagsInNode(&node); err != nil {
		return nil, err
	}
	return yaml.Marshal(&node)
}

// flattenYAMLFunctionTags rewrites a YAML document so that explicit YAML function tags
// (`key: !env "FOO"`) become plain strings (`key: '!env FOO'`).
//
// Atmos serializes stack configs with the function tags restored, but Terraform's yamldecode()
// rejects any tag it does not know (`unsupported tag "!env"`). A document without such tags is
// returned unchanged.
func flattenYAMLFunctionTags(document string) (string, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(document), &root); err != nil {
		return "", err
	}

	changed, err := flattenYAMLFunctionTagsInNode(&root)
	if err != nil {
		return "", err
	}
	if !changed {
		return document, nil
	}

	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(yamlOutputIndent)
	if err := encoder.Encode(&root); err != nil {
		return "", err
	}
	if err := encoder.Close(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// flattenYAMLFunctionTagsInNode flattens the tagged nodes under node and reports whether any changed.
func flattenYAMLFunctionTagsInNode(node *yaml.Node) (bool, error) {
	if node == nil {
		return false, nil
	}

	if isYAMLFunctionTag(node.Tag) {
		expression, err := yamlFunctionExpression(node)
		if err != nil {
			return false, err
		}
		*node = yaml.Node{
			Kind:        yaml.ScalarNode,
			Tag:         "!!str",
			Value:       expression,
			HeadComment: node.HeadComment,
			LineComment: node.LineComment,
			FootComment: node.FootComment,
		}
		return true, nil
	}

	if node.Kind == yaml.ScalarNode {
		// A transported function inside a larger string (for example, a template that rendered
		// one into surrounding text) is never restored as a tag; show it the same way.
		if expression := yamlsource.Expression(node.Value); expression != node.Value {
			node.Value = expression
			return true, nil
		}
		return false, nil
	}

	changed := false
	for _, child := range node.Content {
		childChanged, err := flattenYAMLFunctionTagsInNode(child)
		if err != nil {
			return false, err
		}
		changed = changed || childChanged
	}
	return changed, nil
}

// isYAMLFunctionTag reports whether tag is a local (`!name`) tag rather than a standard (`!!str`) one.
func isYAMLFunctionTag(tag string) bool {
	return strings.HasPrefix(tag, "!") && !strings.HasPrefix(tag, "!!")
}

// yamlFunctionExpression renders a tagged node as "<tag> <argument>". A sequence or mapping
// argument (such as `!terraform.state [vpc, vpc_id]`) is rendered in YAML flow style.
func yamlFunctionExpression(node *yaml.Node) (string, error) {
	argument := node.Value
	if node.Kind != yaml.ScalarNode {
		untagged := *node
		untagged.Tag = ""
		untagged.Style = yaml.FlowStyle
		encoded, err := yaml.Marshal(&untagged)
		if err != nil {
			return "", err
		}
		argument = strings.TrimSpace(string(encoded))
	}

	if argument == "" {
		return node.Tag, nil
	}
	return node.Tag + " " + argument, nil
}
