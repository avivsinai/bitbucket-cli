package cmdutil

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/format"
)

// OutputSettings captures structured output preferences.
type OutputSettings struct {
	Format   string
	JQ       string
	Template string
}

// OutputSettings extracts flags from the command hierarchy with validation.
func ResolveOutputSettings(cmd *cobra.Command) (OutputSettings, error) {
	flags := cmd.Root().PersistentFlags()

	lookup := func(name string) string {
		flag := flags.Lookup(name)
		if flag == nil {
			return ""
		}
		return flag.Value.String()
	}

	jsonEnabled := lookup("json") == "true"
	yamlEnabled := lookup("yaml") == "true"
	formatVal := strings.ToLower(lookup("format"))
	jqExpr := lookup("jq")
	tmpl := lookup("template")
	// A command using --template for input can expose --output-template.
	// Continue accepting existing Go output expressions on --template.
	if flag := cmd.Flags().Lookup("output-template"); flag != nil {
		tmpl = flag.Value.String()
		if value, _ := cmd.Flags().GetString("template"); strings.Contains(value, "{{") {
			if flag.Changed {
				return OutputSettings{}, fmt.Errorf("specify only one output template")
			}
			tmpl = value
		}
	}

	if jsonEnabled && yamlEnabled {
		return OutputSettings{}, fmt.Errorf("cannot use --json and --yaml simultaneously")
	}

	if formatVal != "" && (jsonEnabled || yamlEnabled) {
		return OutputSettings{}, fmt.Errorf("cannot use --format and --json/--yaml simultaneously")
	}

	if formatVal != "" && formatVal != "json" && formatVal != "yaml" {
		return OutputSettings{}, fmt.Errorf("--format %q is not supported; use json or yaml", formatVal)
	}

	if jqExpr != "" && tmpl != "" {
		return OutputSettings{}, fmt.Errorf("cannot use --jq and --template simultaneously")
	}

	format := formatVal
	if format == "" {
		if jsonEnabled {
			format = "json"
		} else if yamlEnabled {
			format = "yaml"
		}
	}

	if jqExpr != "" && format != "json" {
		if format != "" || flags.Changed("json") || flags.Changed("yaml") || flags.Changed("format") {
			return OutputSettings{}, fmt.Errorf("--jq requires JSON output when an output format flag is set")
		}
		format = "json"
	}

	return OutputSettings{
		Format:   format,
		JQ:       jqExpr,
		Template: tmpl,
	}, nil
}

// WriteOutput writes structured output according to user preferences and runs
// fallback when no structured output is requested.
func WriteOutput(cmd *cobra.Command, w io.Writer, data any, fallback func() error) error {
	settings, err := ResolveOutputSettings(cmd)
	if err != nil {
		return err
	}
	opts := format.Options{Format: settings.Format, JQ: settings.JQ, Template: settings.Template}
	return format.Write(w, opts, data, fallback)
}
