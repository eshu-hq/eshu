// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"fmt"
	"strconv"
	"strings"
)

// containerUser validates OCIRunner.User and returns the value for --user. An
// unset user returns "", which selects the sandbox's fixed non-root default.
// Anything else must be a numeric uid or uid:gid with neither part zero. Names
// are refused because the plugin image's /etc/passwd decides which uid a name
// maps to. A bare uid is pinned to a gid of the same number: a container runtime
// gives a uid that is absent from the image's /etc/passwd the root group.
func containerUser(user string) (string, error) {
	if user == "" {
		return "", nil
	}
	uidText, gidText, hasGID := strings.Cut(user, ":")
	if !hasGID {
		gidText = uidText
	}
	uid, uidOK := nonRootID(uidText)
	gid, gidOK := nonRootID(gidText)
	if !uidOK || !gidOK {
		return "", fmt.Errorf("%w: container user %q must be a numeric non-root uid or uid:gid", ErrConfig, user)
	}
	return uid + ":" + gid, nil
}

// nonRootID returns text as a canonical decimal id. It reports false for zero,
// for anything but ASCII digits, and for a value past the 31-bit range container
// runtimes accept, where a wider id could wrap around to root.
func nonRootID(text string) (string, bool) {
	id, err := strconv.ParseUint(text, 10, 31)
	if err != nil || id == 0 {
		return "", false
	}
	return strconv.FormatUint(id, 10), true
}

// ociFlag describes one container flag an operator may add through
// OCIRunner.ExtraArgs.
type ociFlag struct {
	// takesValue is true when the flag needs a value, given as "--flag=value"
	// or as the next argument. A boolean flag takes neither.
	takesValue bool
}

// allowedOCIFlags is the complete set of flags OCIRunner.ExtraArgs accepts.
// Every flag here bounds the resources a plugin may use or labels the
// container; none of them exposes a host path, device, namespace, network,
// port, daemon log driver, identity, environment, or entrypoint. Anything not
// listed is refused, so a flag a future container runtime adds stays refused
// until someone reviews it and adds it here.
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
