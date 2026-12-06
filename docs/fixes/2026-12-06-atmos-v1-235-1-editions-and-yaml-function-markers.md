# Atmos v1.235.1: YAML Function Markers in Provider Output and Changed Atmos Defaults

**Affected Versions:** `cloudposse/utils` provider built with Atmos `v1.234.0` or later, without this fix. Released
provider versions up to `v2.7.0` (Atmos `v1.227.0`) are not affected.

**Severity:** High. Without the fix, data source output changes on every run (a permanent Terraform diff), leaks
local file paths, and `utils_stack_config_yaml` output fails `yamldecode()`. Separately, new Atmos defaults change
data source values silently for projects that do not pin an Atmos edition.

**Fixed in:** provider `v2.8.0` (Atmos `v1.235.1`), [#550](https://github.com/cloudposse/terraform-provider-utils/pull/550)

## Symptoms

Updating the embedded Atmos library from `v1.227.0` to `v1.235.1` without changes to the provider causes two kinds of
problems.

### 1. Internal markers and YAML tags in the output

A stack value written with an explicit YAML function tag and not evaluated, for example:

```yaml
vars:
  vpc_id: !terraform.output vpc vpc_id
```

comes back from `utils_component_config` (with `process_yaml_functions = false`), `utils_deep_merge_yaml` and
`utils_spacelift_stack_config` as an internal Atmos string instead of `"!terraform.output vpc vpc_id"`:

```text
vpc_id: '!atmos-yaml-source:XYJk2bMn_eiWfBh7WJSprA:eyJ0YWci...:vpc vpc_id:atmos-yaml-source-end:XYJk2bMn_eiWfBh7WJSprA'
```

- The random ID is different in every process, so the output changes on every Terraform run.
- The base64 part encodes the absolute path of the stack manifest.

`utils_stack_config_yaml` returns real YAML tags instead (`vpc_id: !terraform.output "vpc vpc_id"`), which Terraform
rejects:

```text
Call to function "yamldecode" failed: unsupported tag "!terraform.output".
```

### 2. Changed values for projects without an Atmos edition

For a project whose `atmos.yaml` has no `edition` and no `templates` section, `utils_component_config` and
`utils_describe_stacks` return different values:

| Stack value | Provider `v2.7.0` | Atmos `v1.235.1` defaults |
|---|---|---|
| `name: "{{ .vars.stage }}-app"` | `{{ .vars.stage }}-app` | `dev-app` |
| `image: "{{ .Values.image }}"` (meant for Helm) | `{{ .Values.image }}` | `<no value>` |
| `region: "!env AWS_REGION"` (quoted), with YAML functions evaluated | `us-east-2` | `!env AWS_REGION` |

## Root Cause

### Internal markers (cloudposse/atmos#3833)

Atmos `v1.234.0` (cloudposse/atmos#3463) made only explicit YAML tags count as functions. To tell a tag from a quoted
string, the Atmos YAML loader now carries each explicit tag through its pipeline as an internal string
(`pkg/function/yamlsource`). The Atmos CLI converts these strings back before printing, but the public Go packages
the provider calls (`pkg/describe`, `pkg/spacelift`, `pkg/stack`, `pkg/utils.UnmarshalYAML`) return them as they are.
`ConvertToYAML`, which `stack.ProcessYAMLConfigFiles` uses for its YAML strings, restores them as real YAML tags.

### Changed defaults (Atmos editions)

Atmos `v1.234.0` also introduced **editions**: an `edition` date in `atmos.yaml` (or the `ATMOS_EDITION` environment
variable) selects the defaults that Atmos used on that date. A project without an `edition` gets the latest defaults.
Two changes after Atmos `v1.227.0` affect the provider's data sources:

| Edition date | Key | Before | After |
|---|---|---|---|
| `2026-10-20` | `yaml_functions.explicit_tags` | quoted strings such as `"!env FOO"` are evaluated as functions | only explicit tags (`key: !env FOO`) are functions |
| `2026-10-26` | `templates.settings.enabled` (and `sprig`, `gomplate`) | stack templates are disabled unless `atmos.yaml` enables them | stack templates are enabled when `atmos.yaml` does not configure them |

Users pick up provider releases through floating constraints. For example,
[`terraform-yaml-stack-config`](https://github.com/cloudposse/terraform-yaml-stack-config) v2 accepts
`cloudposse/utils >= 2.0.0, < 3.0.0`, so `terraform init -upgrade` or a missing lock file moves a project to a new
provider release, often without an Atmos CLI upgrade.

## Fix

### 1. Plain strings in the output (`internal/provider/yaml_utils.go`)

- **`marshalYAMLOutput`** encodes the data source result to a `yaml.Node` tree, converts every internal marker to its
  `"!tag argument"` form (`yamlsource.Expression`), and replaces any custom YAML tag with a plain string. Used by
  `utils_component_config`, `utils_describe_stacks`, `utils_deep_merge_yaml` and `utils_spacelift_stack_config`.
  Working on the node tree also covers values held in structs, such as the `sources` section of a component, which
  `yamlsource.Display` does not reach.
- **`flattenYAMLFunctionTags`** rewrites each YAML document returned by `utils_stack_config_yaml` so that tags such
  as `!env "FOO"` become `'!env FOO'`. A document without such tags is returned unchanged.

Data without YAML functions marshals byte-identically to `yaml.Marshal`.

### 2. Previous Atmos defaults for projects without an edition (`internal/provider/atmos_edition.go`)

When a project does not select an edition, the provider applies edition **`2026-08-26`** (the release date of Atmos
`v1.227.0`, which provider `v2.7.0` embeds). This value is fixed for the 2.x release line.

For every read of `utils_component_config`, `utils_describe_stacks`, `utils_stack_config_yaml` and
`utils_spacelift_stack_config`, while holding `atmosMu` (the mutex that serializes all Atmos calls),
`applyCompatAtmosEdition`:

1. uses the project's edition if `ATMOS_EDITION` is set to a non-empty value;
2. otherwise loads `atmos.yaml` and uses its `edition` if one is set;
3. otherwise sets `ATMOS_EDITION=2026-08-26` for the Atmos call, then restores the variable to its previous state
   (unset, empty, or its old value).

`utils_deep_merge_yaml` and `utils_deep_merge_json` do not load `atmos.yaml`; their output is unchanged from `v2.7.0`.

Under edition `2026-08-26`, Atmos does not create internal markers for stack values, so fix 1 matters for projects
that opt in to a later edition and for `utils_deep_merge_yaml`.

## Behavior When Projects Pin an Edition

Both the Atmos CLI and the provider read the same `atmos.yaml` and the same `ATMOS_EDITION`. When a project pins any
edition, the provider uses that pin, so both tools apply the same defaults. The provider's default applies only when
the project pins nothing.

### Atmos edition semantics this relies on

From the Atmos editions design (`docs/prd/editions.md` in the Atmos repository):

- **Precedence:** `--edition` flag, then `ATMOS_EDITION`, then `edition` in `atmos.yaml`. The provider has no flag.
- **Pinned at date D:** each journal entry dated after D supplies its old value; entries dated on or before D apply
  their new value. Partial dates round to the end of the period (`"2026"` means `2026-12-31`).
- **Only changed defaults are journaled.** New settings and new YAML functions keep their initial default under any
  pin, so they also work under the provider's default edition.
- **Values set in `atmos.yaml` always win.** Editions change defaults only. For example,
  `templates.settings.enabled: true` is used as written under any edition.
- **The journal is append-only.** Old editions keep producing the old defaults.
- **No upper bound.** A pin dated after the embedded Atmos release means "the latest defaults this Atmos knows".

### Example

A stack manifest, with no `templates` section in `atmos.yaml`:

```yaml
components:
  terraform:
    app:
      vars:
        name: "{{ .vars.stage }}-app"     # Atmos template
        image: "{{ .Values.image }}"      # meant for Helm, not Atmos
        region: "!env AWS_REGION"         # quoted function string
```

Values returned by `utils_component_config` (with `process_yaml_functions = true`) and `utils_describe_stacks`:

| Project setup | Atmos CLI | Provider `v2.8.0` returns | CLI and provider agree? |
|---|---|---|---|
| no `edition` | before `v1.234.0` | `{{ .vars.stage }}-app`, `{{ .Values.image }}`, `us-east-2` (same as `v2.7.0`) | yes |
| no `edition` | `v1.235.1` | same as above | **no**: the CLI returns `dev-app`, `<no value>`, `!env AWS_REGION`; pinning an edition aligns them |
| `edition: "2026-08-26"` (any date before `2026-10-20`, for example `"2025"`) | `v1.235.1` | same as `v2.7.0` | yes |
| `edition: "2026-12-06"` (or `"2026-12"`, `"2026"`) | `v1.235.1` | `dev-app`, `<no value>`, `!env AWS_REGION` | yes |
| `edition: "2027-06"` (newer than the embedded Atmos) | a later Atmos release | the latest defaults that Atmos `v1.235.1` knows | only when the CLI and provider versions match, which is the existing rule in [versions.md](../versions.md) |
| explicit setting, for example `templates.settings.enabled: true` | any | uses the setting | yes |

## Backward Compatibility

### Verification

- The provider's output was compared with provider `v2.7.0` (`main`) on the repository examples and on a project
  without an `edition` or a `templates` section. All data source values are identical, except:
  - the Spacelift `dependencies.components` change below;
  - one `utils_describe_stacks` component whose source manifest varies between runs on both versions, because the
    examples define `vpc` for `tenant1-ue2-dev` in two manifests.
- Tag-free `describe stacks` output (720 KB) and Spacelift output (47 stacks) are byte-identical to plain
  `yaml.Marshal`.
- Pins dated after the embedded Atmos (`2027-06-01`, `2030`) give the latest defaults that Atmos `v1.235.1` knows; an
  old pin (`2025`) gives the Atmos `v1.227.0` defaults.

### Changes for every project

- **Spacelift dependencies honor `dependencies.components`** (cloudposse/atmos#3734, not tied to an edition). In
  `utils_spacelift_stack_config`, a component that declares Terraform dependencies in `dependencies.components` now
  gets `depends-on:` labels for them, and its deprecated `settings.depends_on` is ignored.
- **New keys in some outputs:** an empty `aws/cloudformation: {}` component type in `utils_stack_config_yaml`, and new
  Atmos settings in the `atmos_cli_config` section of `utils_component_config`.

### Risks

1. **Unpinned projects drift from an upgraded CLI.** A project without an `edition` that upgrades its Atmos CLI gets
   the latest defaults from the CLI and the `2026-08-26` defaults from the provider. The gap grows as Atmos changes
   more defaults. The upgrade notes tell users to pin `edition`, which Atmos recommends anyway. A Terraform warning for
   unpinned projects could reinforce this.
2. **The fix relies on Atmos keeping old behavior for old editions.** Atmos makes the same promise to every CLI user
   who pins an old date, and its journal is append-only. If Atmos retired a legacy behavior, pinned CLI users would
   break the same way, and the provider would move its default date.
3. **Not every change is tied to an edition.** Bug fixes such as cloudposse/atmos#3734 change for everyone; they are
   called out in the upgrade notes.
4. **The default is applied through the process environment.** Setting `ATMOS_EDITION` is safe only because every
   Atmos call in the provider is serialized by `atmosMu`, and it loads `atmos.yaml` once more per read.
   cloudposse/atmos#3834 asks for a supported option to replace it.

## Rollout

- Provider `v2.8.0` with Atmos `v1.235.1`; compatibility row and the **Upgrading to `cloudposse/utils` v2.8.0** section
  in [versions.md](../versions.md) and the README, including how users opt in to the new defaults.
- When cloudposse/atmos#3833 and cloudposse/atmos#3834 ship, update Atmos again and switch `applyCompatAtmosEdition`
  to the supported default-edition option, without changing user-visible behavior.
- Revisit the default edition in the next major release (`v3.0.0`).

## Alternative Approaches Considered

- **No default edition.** Simplest, and the provider always matches an unpinned CLI of the same version. But projects
  whose provider upgrades through a floating constraint, without a CLI upgrade, get changed values with no error.
- **Release as `v3.0.0`.** No silent upgrades, but `terraform-yaml-stack-config` v2 requires `< 3.0.0`, so its users
  could not upgrade at all.
- **Release notes only.** They reach only the users who read them.
- **Wait for the Atmos fix for cloudposse/atmos#3833.** It removes the internal markers but does not change the edition
  defaults, which every later Atmos release keeps.

## References

- Atmos release: https://github.com/cloudposse/atmos/releases/tag/v1.235.1
- cloudposse/atmos#3833: public API returns internal `!atmos-yaml-source:` markers
- cloudposse/atmos#3834: public option for a default edition
- cloudposse/atmos#3463: explicit YAML function tags and editions
- cloudposse/atmos#3734: Spacelift `dependencies.components`
- Tests: `internal/provider/yaml_utils_test.go`, `internal/provider/atmos_edition_test.go`
