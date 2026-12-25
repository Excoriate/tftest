package cli

import (
	"fmt"
	"strings"
)

// completion writes a static script. It never calls tftest back, so pressing Tab
// cannot run anything.
func completion(shell string) (string, error) {
	switch shell {
	case "bash":
		return bashCompletion(), nil
	case "zsh":
		return zshCompletion(), nil
	case "fish":
		return fishCompletion(), nil
	}
	shells := commandNamed(completionCmd).arg.choices
	e := usageError{msg: "completion needs a shell: " + list(shells, "or"), hint: seeHelp(completionCmd)}
	if shell != "" {
		e.msg = fmt.Sprintf("completion does not support %q; use %s", shell, list(shells, "or"))
		if near := closest(shell, shells); near != "" {
			e.hint = didYouMean(completionCmd + " " + near)
		}
	}
	return "", e
}

// firstWords lists what can follow tftest, with a description for each.
func firstWords() (words, purposes []string) {
	seen := map[string]bool{}
	for _, c := range commands {
		first, _, two := strings.Cut(c.name, " ")
		if seen[first] {
			continue
		}
		seen[first] = true
		purpose := c.purpose
		if two {
			purpose = "Choose " + list(subcommands(first), "or")
		}
		words, purposes = append(words, first), append(purposes, purpose)
	}
	return words, purposes
}

// argChoices adds the command names to help, which takes them as its argument.
func (c command) argChoices() []string {
	if c.name == helpCmd {
		words, _ := firstWords()
		return words
	}
	return c.arg.choices
}

func (c command) flagWords() []string {
	names := flagNames(c)
	for i := range names {
		names[i] = "--" + names[i]
	}
	return names
}

// Everything below comes from the table, not from a user, and holds no shell
// syntax except where a quoting helper is used.

func bashCompletion() string {
	var b strings.Builder
	b.WriteString(`# bash completion for tftest. Load it with: source <(tftest completion bash)
_tftest() {
  local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]}
  local cmd=${COMP_WORDS[1]} at=2 words=
  COMPREPLY=()
  # Bash splits --format=json into three words.
  if [[ $cur == = ]]; then
    cur=
  elif [[ $prev == = ]]; then
    prev=${COMP_WORDS[COMP_CWORD-2]}
  fi
  if ((COMP_CWORD == 1)); then
`)
	first, _ := firstWords()
	fmt.Fprintf(&b, "    COMPREPLY=($(compgen -W '%s --help --version' -- \"$cur\"))\n    return\n  fi\n", strings.Join(first, " "))
	b.WriteString("  case $cmd in\n")
	for _, word := range first {
		if subs := subcommands(word); len(subs) > 0 {
			fmt.Fprintf(&b, `    %s)
      if ((COMP_CWORD == 2)); then
        COMPREPLY=($(compgen -W '%s --help' -- "$cur"))
        return
      fi
      cmd="$cmd ${COMP_WORDS[2]}" at=3 ;;
`, word, strings.Join(subs, " "))
		}
	}
	b.WriteString("  esac\n  case \"$cmd $prev\" in\n")
	for _, c := range commands {
		for _, f := range c.flags {
			switch {
			case len(f.choices) > 0:
				fmt.Fprintf(&b, "    '%s --%s') COMPREPLY=($(compgen -W '%s' -- \"$cur\")); return ;;\n", c.name, f.name, strings.Join(f.choices, " "))
			case f.value != "":
				fmt.Fprintf(&b, "    '%s --%s') return ;;\n", c.name, f.name)
			}
		}
	}
	b.WriteString("  esac\n  case $cmd in\n")
	for _, c := range commands {
		fmt.Fprintf(&b, "    '%s')\n      if [[ $cur == -* ]]; then words='%s'", c.name, strings.Join(c.flagWords(), " "))
		if choices := c.argChoices(); len(choices) > 0 {
			fmt.Fprintf(&b, "\n      elif ((COMP_CWORD == at)); then words='%s'", strings.Join(choices, " "))
		}
		b.WriteString("; fi ;;\n")
	}
	b.WriteString(`  esac
  if [[ -n $words ]]; then
    COMPREPLY=($(compgen -W "$words" -- "$cur"))
  fi
}
# With no match, bash completes file names.
complete -o bashdefault -o default -F _tftest tftest
`)
	return b.String()
}

// zshWord escapes a value for a single-quoted _describe or _arguments spec.
func zshWord(s string) string {
	return strings.NewReplacer(`\`, `\\`, `:`, `\:`, `[`, `\[`, `]`, `\]`, `'`, `'\''`).Replace(s)
}

func zshAction(kind valueKind, choices []string) string {
	switch {
	case len(choices) > 0:
		return "(" + strings.Join(choices, " ") + ")"
	case kind == filePath:
		return "_files"
	case kind == dirPath:
		return "_files -/"
	default:
		return " "
	}
}

func zshCompletion() string {
	var b strings.Builder
	b.WriteString(`#compdef tftest
# zsh completion for tftest. Load it after compinit with: source <(tftest completion zsh)
_tftest() {
  local -a found
  if (( CURRENT == 2 )); then
    found=(
`)
	first, purposes := firstWords()
	for i, word := range first {
		fmt.Fprintf(&b, "      '%s:%s'\n", word, zshWord(purposes[i]))
	}
	b.WriteString("    )\n    _describe command found\n    return\n  fi\n  local cmd=$words[2]\n  case $cmd in\n")
	for _, word := range first {
		subs := subcommands(word)
		if len(subs) == 0 {
			continue
		}
		fmt.Fprintf(&b, "    %s)\n      if (( CURRENT == 3 )); then\n        found=(\n", word)
		for _, sub := range subs {
			fmt.Fprintf(&b, "          '%s:%s'\n", sub, zshWord(commandNamed(word+" "+sub).purpose))
		}
		b.WriteString("        )\n        _describe command found\n        return\n      fi\n      cmd=\"$cmd $words[3]\"\n      shift words; (( CURRENT-- )) ;;\n")
	}
	b.WriteString("  esac\n  shift words; (( CURRENT-- ))\n  case $cmd in\n")
	for _, c := range commands {
		fmt.Fprintf(&b, "    '%s')\n      _arguments", c.name)
		for _, f := range c.flags {
			if f.value == "" {
				fmt.Fprintf(&b, " \\\n        '--%s[%s]'", f.name, zshWord(f.usage))
				continue
			}
			fmt.Fprintf(&b, " \\\n        '--%s=[%s]:%s:%s'", f.name, zshWord(f.usage), zshWord(f.value), zshAction(f.kind, f.choices))
		}
		b.WriteString(" \\\n        '(- *)'{-h,--help}'[Show this help]'")
		if c.arg.name != "" {
			fmt.Fprintf(&b, " \\\n        '1:%s:%s'", zshWord(c.arg.name), zshAction(c.arg.kind, c.argChoices()))
		}
		b.WriteString(" ;;\n")
	}
	b.WriteString(`  esac
}
# Autoloaded from fpath, the file is the function body. Sourced, it registers itself.
if [[ $funcstack[1] == _tftest ]]; then
  _tftest "$@"
else
  compdef _tftest tftest
fi
`)
	return b.String()
}

func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func fishCompletion() string {
	var b strings.Builder
	b.WriteString(`# fish completion for tftest
# True when the words typed so far are exactly tftest followed by these.
function __tftest_at
    set -l words (commandline -opc)
    set -e words[1]
    test "$words" = "$argv"
end
# True when the words typed so far start with tftest and these.
function __tftest_in
    set -l words (commandline -opc)
    set -e words[1]
    set -l n (count $argv)
    test (count $words) -ge $n; and test "$words[1..$n]" = "$argv"
end
complete -c tftest -e
complete -c tftest -n '__tftest_at' -f
complete -c tftest -n '__tftest_at' -l version -d 'Show the installed build version'
complete -c tftest -s h -l help -d 'Show help'
`)
	first, purposes := firstWords()
	for i, word := range first {
		fmt.Fprintf(&b, "complete -c tftest -n '__tftest_at' -a %s -d %s\n", word, fishQuote(purposes[i]))
		for _, sub := range subcommands(word) {
			fmt.Fprintf(&b, "complete -c tftest -n '__tftest_at %s' -f -a %s -d %s\n", word, sub, fishQuote(commandNamed(word+" "+sub).purpose))
		}
	}
	for _, c := range commands {
		if choices := c.argChoices(); len(choices) > 0 {
			fmt.Fprintf(&b, "complete -c tftest -n '__tftest_at %s' -f -a %s\n", c.name, fishQuote(strings.Join(choices, " ")))
		}
		for _, f := range c.flags {
			fmt.Fprintf(&b, "complete -c tftest -n '__tftest_in %s' -l %s -d %s", c.name, f.name, fishQuote(f.usage))
			switch {
			case len(f.choices) > 0:
				fmt.Fprintf(&b, " -x -a %s", fishQuote(strings.Join(f.choices, " ")))
			case f.kind == dirPath:
				b.WriteString(" -x -a '(__fish_complete_directories)'")
			case f.kind == filePath:
				b.WriteString(" -r -F")
			case f.value != "":
				b.WriteString(" -x")
			}
			b.WriteByte('\n')
		}
	}
	return b.String()
}
