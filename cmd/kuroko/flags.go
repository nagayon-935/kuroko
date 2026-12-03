package main

import (
	"flag"
	"fmt"
	"strings"
)

// splitFlags separates interspersed flags and positional arguments before "--"
// so subcommands can accept flags both before and after positional args. It
// inspects fs to distinguish boolean flags from value flags, treats "-" as a
// positional argument, and preserves "--flag=val".
func splitFlags(fs *flag.FlagSet, args []string) (flagArgs, posArgs []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			posArgs = append(posArgs, arg)
			continue
		}
		name := strings.TrimPrefix(arg[1:], "-")
		name, _, hasValue := strings.Cut(name, "=")
		flagArgs = append(flagArgs, arg)
		if hasValue {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			continue
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		if i+1 >= len(args) {
			return nil, nil, fmt.Errorf("%s requires a value", arg)
		}
		i++
		flagArgs = append(flagArgs, args[i])
	}
	return flagArgs, posArgs, nil
}
