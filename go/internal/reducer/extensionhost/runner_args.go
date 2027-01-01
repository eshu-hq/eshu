// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"fmt"
	"strings"
)

// ociFlag describes one container flag an operator may add through
// OCIRunner.ExtraArgs.
type ociFlag struct {
	// takesValue is true when the flag needs a value, given as "--flag=value"
	// or as the next argument. A boolean flag takes neither.
	takesValue bool
}

// allowedOCIFlags is the complete set of flags OCIRunner.ExtraArgs accepts.
// Every flag here bounds the resources a plugin may use or labels and logs the
// container; none of them exposes a host path, device, namespace, network,
// port, identity, environment, or entrypoint. Anything not listed is refused,
// so a flag a future container runtime adds stays refused until someone
// reviews it and adds it here.
var allowedOCIFlags = map[string]ociFlag{
	"--memory":       {takesValue: true},
	"-m":             {takesValue: true},
	"--memory-swap":  {takesValue: true},
	"--cpus":         {takesValue: true},
	"--cpu-shares":   {takesValue: true},
	"--cpu-quota":    {takesValue: true},
	"--cpu-period":   {takesValue: true},
	"--pids-limit":   {takesValue: true},
	"--label":        {takesValue: true},
	"-l":             {takesValue: true},
	"--log-driver":   {takesValue: true},
	"--log-opt":      {takesValue: true},
	"--stop-timeout": {takesValue: true},
	"--init":         {},
}

// rejectUnapprovedArgs refuses every ExtraArgs entry that is not an allowlisted
// flag in one of three exact spellings: "--flag", "--flag=value", or "--flag"
// followed by a value argument. A bare argument that no flag consumes is
// refused because the container runtime would read it as the image or command.
// A value that starts with "-" is refused so one flag cannot smuggle another.
func rejectUnapprovedArgs(args []string) error {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, hasValue := strings.Cut(arg, "=")
		flag, ok := allowedOCIFlags[name]
		if !ok {
			return fmt.Errorf("%w: container flag %q is not on the sandbox allowlist", ErrConfig, arg)
		}
		switch {
		case !flag.takesValue && hasValue:
			return fmt.Errorf("%w: container flag %q takes no value", ErrConfig, name)
		case !flag.takesValue:
			continue
		case hasValue:
			if err := checkOCIFlagValue(name, value); err != nil {
				return err
			}
		default:
			if i+1 >= len(args) {
				return fmt.Errorf("%w: container flag %q needs a value", ErrConfig, name)
			}
			i++
			if err := checkOCIFlagValue(name, args[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkOCIFlagValue(name, value string) error {
	if strings.TrimSpace(value) == "" || strings.HasPrefix(value, "-") {
		return fmt.Errorf("%w: container flag %q has an empty or flag-like value %q", ErrConfig, name, value)
	}
	return nil
}
