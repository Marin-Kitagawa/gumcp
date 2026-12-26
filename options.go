package main

import (
	"fmt"
	"strings"
)

// Options holds the command line configuration for gumcp.
type Options struct {
	Recursive     bool
	Dereference   bool
	NoDereference bool
	Preserve      bool
	NoClobber     bool
	Force         bool
	Verbose       bool
	NoProgress    bool
	NoResume      bool
	StateDir      string
	TargetDir     string
	NoTargetDir   bool
	Sources       []string
	Dest          string
	ShowHelp      bool
	ShowVersion   bool
}

const helpText = `gumcp - a beautiful, resumable cp replacement built with Charm's gum and Bubble Tea

Usage:
  gumcp [OPTIONS] SOURCE... DEST
  gumcp [OPTIONS] -t DIRECTORY SOURCE...

Sources can be files, symlinks, or directories (with -r). If DEST is an
existing directory, each source is copied into it using its base name.

Options:
  -r, -R, --recursive          copy directories recursively
  -L, --dereference            always follow symbolic links in SOURCE
  -P, --no-dereference         never follow symbolic links in SOURCE
  -a, --archive                same as -dR --preserve
  -d                           same as --no-dereference --preserve
  -p, --preserve               preserve mode and modification time
  -n, --no-clobber             do not overwrite an existing file
  -f, --force                  accepted for cp compatibility
  -v, --verbose                print copied paths
  -t, --target-directory DIR   copy all SOURCE arguments into DIR
  -T, --no-target-directory    treat DEST as a normal file
      --no-progress            disable the interactive progress bar
      --no-resume              do not resume interrupted copies; start over
      --resume                 resume interrupted copies (default)
      --state-dir DIR          directory for resume metadata
  -h, --help                   show this help and exit
  -V, --version                show version and exit

Resume:
  While copying a file, gumcp records the source path, size, and modification
  time in a small state file. If the copy is interrupted (for example with
  Ctrl+C), running the same command again continues from the destination's
  current size instead of starting over. State files live in
  $XDG_STATE_HOME/gumcp (or ~/.local/state/gumcp on Unix) and are removed once
  a file is copied completely. Use --no-resume to disable this behavior.
`

// parseArgs parses cp-style command line arguments, including clustered short
// flags such as -rfv and --flag=value forms.
func parseArgs(args []string) (Options, error) {
	var opts Options
	var positional []string
	endOfFlags := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if endOfFlags || arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		if arg == "--" {
			endOfFlags = true
			continue
		}

		if strings.HasPrefix(arg, "--") {
			name, value, hasValue := strings.Cut(arg[2:], "=")
			takeValue := func() (string, error) {
				if hasValue {
					return value, nil
				}
				if i+1 >= len(args) {
					return "", fmt.Errorf("option '--%s' requires an argument", name)
				}
				i++
				return args[i], nil
			}

			switch name {
			case "recursive":
				opts.Recursive = true
			case "dereference":
				opts.Dereference = true
			case "no-dereference":
				opts.NoDereference = true
			case "archive":
				opts.Recursive = true
				opts.Preserve = true
				opts.NoDereference = true
			case "preserve":
				// Both --preserve and --preserve=mode,timestamps are accepted.
				opts.Preserve = true
			case "no-clobber":
				opts.NoClobber = true
			case "force":
				opts.Force = true
			case "verbose":
				opts.Verbose = true
			case "no-progress":
				opts.NoProgress = true
			case "no-resume":
				opts.NoResume = true
			case "resume":
				opts.NoResume = false
			case "target-directory":
				v, err := takeValue()
				if err != nil {
					return opts, err
				}
				opts.TargetDir = v
			case "no-target-directory":
				opts.NoTargetDir = true
			case "state-dir":
				v, err := takeValue()
				if err != nil {
					return opts, err
				}
				opts.StateDir = v
			case "help":
				opts.ShowHelp = true
			case "version":
				opts.ShowVersion = true
			default:
				return opts, fmt.Errorf("unrecognized option '--%s'", name)
			}
			continue
		}

		// Short flags, possibly clustered: -rfv, -tDIR, -t DIR.
		cluster := arg[1:]
		for j := 0; j < len(cluster); j++ {
			ch := cluster[j]
			switch ch {
			case 'r', 'R':
				opts.Recursive = true
			case 'L':
				opts.Dereference = true
			case 'P':
				opts.NoDereference = true
			case 'a':
				opts.Recursive = true
				opts.Preserve = true
				opts.NoDereference = true
			case 'd':
				opts.NoDereference = true
				opts.Preserve = true
			case 'p':
				opts.Preserve = true
			case 'n':
				opts.NoClobber = true
			case 'f':
				opts.Force = true
			case 'v':
				opts.Verbose = true
			case 'T':
				opts.NoTargetDir = true
			case 'h':
				opts.ShowHelp = true
			case 'V':
				opts.ShowVersion = true
			case 't':
				var v string
				if j+1 < len(cluster) {
					v = cluster[j+1:]
					j = len(cluster)
				} else {
					if i+1 >= len(args) {
						return opts, fmt.Errorf("option '-t' requires an argument")
					}
					i++
					v = args[i]
				}
				opts.TargetDir = v
			default:
				return opts, fmt.Errorf("invalid option -- '%c'", ch)
			}
			if ch == 't' {
				break
			}
		}
	}

	if opts.ShowHelp || opts.ShowVersion {
		return opts, nil
	}
	if opts.Dereference && opts.NoDereference {
		return opts, fmt.Errorf("options -L and -P are mutually exclusive")
	}

	if opts.TargetDir != "" {
		if len(positional) == 0 {
			return opts, fmt.Errorf("missing source operand")
		}
		opts.Sources = positional
		opts.Dest = opts.TargetDir
	} else {
		if len(positional) < 2 {
			return opts, fmt.Errorf("missing destination operand")
		}
		opts.Sources = positional[:len(positional)-1]
		opts.Dest = positional[len(positional)-1]
	}

	if opts.NoTargetDir && opts.TargetDir != "" {
		return opts, fmt.Errorf("options -t and -T are mutually exclusive")
	}
	if opts.NoTargetDir && len(opts.Sources) != 1 {
		return opts, fmt.Errorf("option -T requires exactly one source")
	}
	return opts, nil
}
