package main

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestUninstallUserApp(t *testing.T) {
	for _, tc := range []struct {
		name, pkg, list, result string
		listError               bool
		wantCalls               int
		ok                      bool
	}{
		{"user", "com.example.app", "package:com.example.app", "Success", false, 2, true},
		{"system", "com.android.settings", "package:com.example.app", "Success", false, 1, false},
		{"prefix", "com.example", "package:com.example.app", "Success", false, 1, false},
		{"query error", "com.example.app", "", "Success", true, 1, false},
		{"false success", "com.example.app", "package:com.example.app", "Failure: Success unavailable", false, 2, false},
		{"injection", "com.example;id", "", "", false, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			run := func(ctx context.Context, exe string, args ...string) (string, error) {
				calls++
				if exe != "/system/bin/pm" {
					t.Fatal(exe)
				}
				if calls == 1 {
					if strings.Join(args, " ") != "list packages -3 --user 0" {
						t.Fatal(args)
					}
					if tc.listError {
						return "", errors.New("denied")
					}
					return tc.list, nil
				}
				if strings.Join(args, " ") != "uninstall --user 0 "+tc.pkg {
					t.Fatal(args)
				}
				return tc.result, nil
			}
			e := uninstallUserApp(context.Background(), tc.pkg, run)
			if (e == nil) != tc.ok || calls != tc.wantCalls {
				t.Fatal(e, calls)
			}
		})
	}
}
