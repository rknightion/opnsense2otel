package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

const unknownActionMethod = "UNKNOWN"

// A snapshot belongs to the requested branch even when plugins used its default branch.
type snapshot struct {
	Revision string   `json:"revision"`
	Parser   string   `json:"parser"`
	Fallback string   `json:"fallback,omitempty"`
	Actions  []string `json:"actions"`
}

// actionPath drops positional arguments only after the complete action segment.
func actionPath(path string) string {
	parts := strings.SplitN(normalize(path), "/", 4)
	if len(parts) < 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return ""
	}
	return strings.Join(parts[:3], "/")
}

// history runs only on a successful strict extraction. Its summary never feeds
// the drift report, exit code or issue automation.
func history(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("history", flag.ContinueOnError)
	var current snapshot
	branch := flags.String("branch", "", "tracked upstream branch")
	component := flags.String("component", "", "core or plugins")
	flags.StringVar(&current.Revision, "revision", "", "resolved component commit")
	flags.StringVar(&current.Parser, "parser", "", "resolved docs parser commit")
	flags.StringVar(&current.Fallback, "fallback", "", "plugins default branch if substituted")
	file := flags.String("state", "", "history JSON file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 || *file == "" || *branch == "" || (*component != "core" && *component != "plugins") || current.Revision == "" || current.Parser == "" {
		return errors.New("history requires --state, --branch, --component, --revision, --parser and a manifest")
	}
	actions, err := readActions(flags.Arg(0))
	if err != nil {
		return err
	}
	current.Actions = slices.Sorted(maps.Keys(actions))

	state := map[string]snapshot{}
	data, err := os.ReadFile(*file)
	if err == nil {
		if err := json.Unmarshal(data, &state); err != nil {
			return err
		}
		if state == nil {
			return errors.New("invalid history")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	key := *branch + "/" + *component
	reportActions(out, key, current, state[key], actions)
	state[key] = current
	data, err = json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*file+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(*file+".tmp", *file)
}

func readActions(file string) (map[string]bool, error) {
	ups, err := loadUpstream(file)
	if err != nil {
		return nil, err
	}
	if len(ups) == 0 {
		return nil, errors.New("empty extraction")
	}
	actions := map[string]bool{}
	for _, u := range ups {
		path := actionPath(u.Path)
		if path == "" || u.Methods == nil {
			return nil, fmt.Errorf("incomplete action %q", u.Path)
		}
		// The extractor explicitly emits [] for firmware status because the
		// optional POST probe does not establish a verb restriction. Track the
		// declaration without guessing a verb. Missing or null fields still fail.
		if len(u.Methods) == 0 {
			actions[unknownActionMethod+" "+path] = true
		}
		for _, method := range u.Methods {
			if method == "" {
				return nil, fmt.Errorf("empty method for %q", u.Path)
			}
			actions[strings.ToUpper(method)+" "+path] = true
		}
	}
	return actions, nil
}

func reportActions(out io.Writer, key string, current, prev snapshot, actions map[string]bool) {
	fmt.Fprintf(out, "### API actions for `%s`\n\nRevision `%s`, parser `%s`", key, current.Revision, current.Parser)
	if current.Fallback != "" {
		fmt.Fprintf(out, ", plugins fallback `%s`", current.Fallback)
	}
	fmt.Fprint(out, "\n\n")
	if prev.Revision == "" {
		fmt.Fprintln(out, "First baseline.")
	} else {
		fmt.Fprintf(out, "Compared with `%s` (parser `%s`)", prev.Revision, prev.Parser)
		if prev.Fallback != "" {
			fmt.Fprintf(out, ", plugins fallback `%s`", prev.Fallback)
		}
		fmt.Fprint(out, "\n\n")
		for _, a := range prev.Actions {
			delete(actions, a)
		}
		consumed := map[string]bool{}
		for _, e := range manifestEndpoints() {
			path := actionPath(e.Path)
			consumed[e.Method+" "+path] = true
			consumed[unknownActionMethod+" "+path] = true
		}
		fmt.Fprintf(out, "Additions: %d\n\n", len(actions))
		for _, a := range slices.Sorted(maps.Keys(actions)) {
			usage := "unused"
			if consumed[a] {
				usage = "already consumed"
			}
			fmt.Fprintf(out, "- `%s` (%s)\n", a, usage)
		}
	}
	fmt.Fprintln(out)
}
