// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"fmt"
	"strings"
)

// accountEnvVar names the environment variable that supplies the GitHub login
// when the -account flag is omitted.
const accountEnvVar = "ESHU_PR_WATCH_ACCOUNT"

// resolveAccount picks the GitHub login the watcher pins. An explicit -account
// flag wins, followed by ESHU_PR_WATCH_ACCOUNT from environ. The shared gh
// keyring holds more than one login, so guessing from "whoever is active" is
// how a watcher ends up reading as the wrong user (a 404 that never matches).
// When neither source provides a login, resolveAccount returns an explicit
// error.
func resolveAccount(flagValue string, environ []string) (string, error) {
	if login := strings.TrimSpace(flagValue); login != "" {
		return login, nil
	}
	if login := strings.TrimSpace(lookupEnv(environ, accountEnvVar)); login != "" {
		return login, nil
	}
	return "", fmt.Errorf("GitHub account is required; pass -account or set %s", accountEnvVar)
}

// lookupEnv returns the last value of name in environ, matching os/exec and
// POSIX getenv semantics when a key appears more than once.
func lookupEnv(environ []string, name string) string {
	prefix := name + "="
	val := ""
	for _, kv := range environ {
		if strings.HasPrefix(kv, prefix) {
			val = strings.TrimPrefix(kv, prefix)
		}
	}
	return val
}
