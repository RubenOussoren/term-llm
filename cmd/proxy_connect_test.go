package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/exitcode"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestProxyRunClaudeCommandIsIsolatedAndNeverAcceptsVendorCredentials(t *testing.T) {
	root := newProxyCommand()
	leaf, args, err := root.Find([]string{"run", "claude"})
	if err != nil || len(args) != 0 || leaf.Annotations["isolated-startup"] != "true" {
		t.Fatal("Claude proxy run must use isolated startup", err, args)
	}
	for _, name := range []string{"url", "token", "claude-command"} {
		if leaf.Flags().Lookup(name) == nil {
			t.Fatal("missing flag", name)
		}
	}
	for _, name := range []string{"account", "name", "reconnect", "paste-token", "no-browser", "cancel", "admin-token", "access-token", "refresh-token", "proxy-all-providers"} {
		if leaf.Flags().Lookup(name) != nil {
			t.Fatal("retired or credential/global rebind flag is forbidden", name)
		}
	}
	if leaf.Args == nil {
		t.Fatal("native arguments must be forwarded")
	}
	if _, _, err := root.Find([]string{"connect", "claude"}); err == nil {
		t.Fatal("retired connect command is still registered")
	}
	undo, _, err := root.Find([]string{"disconnect", "claude"})
	if err != nil || undo.Annotations["isolated-startup"] != "true" {
		t.Fatal("missing isolated legacy Claude undo")
	}
}

func TestProxyRunClaudeHelpDocumentsNativeArgumentSeparator(t *testing.T) {
	root := newProxyCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"run", "claude", "--help"})
	must.NoErr(t, root.Execute())
	help := out.String()
	for _, want := range []string{"--url", "--token", "--claude-command", "proxy run claude -- --resume"} {
		if !strings.Contains(help, want) {
			t.Fatalf("help missing %q:\n%s", want, help)
		}
	}
	if strings.Contains(help, "--paste-token") || strings.Contains(help, "--admin-token") {
		t.Fatalf("retired/unsafe flag in help:\n%s", help)
	}
}

func TestProxyRunClaudeAcceptsNativeFlagsOnlyAfterSeparator(t *testing.T) {
	root := newProxyCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	// A native flag before -- is a term-llm parse error; after -- it is
	// forwarded. No metadata request is made because the explicit binding is
	// rejected before any network call.
	root.SetArgs([]string{"run", "claude", "--url", "https://127.0.0.1:1/claude-bin", "--token", "sk-ant-vendor-credential", "--", "--resume"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "scoped proxy client token") {
		t.Fatalf("vendored token or native argument handling changed: %v", err)
	}
}

func TestProxyRunAgyHelpDocumentsPersonalLogin(t *testing.T) {
	root := newProxyCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"run", "agy", "--help"})
	must.NoErr(t, root.Execute())
	for _, want := range []string{"personal Antigravity subscription", "proxy run agy -- acp --login", "--agy-command", "--url", "--token"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("agy help missing %q", want)
		}
	}
}

func TestProxyRunColabCommandAndHelp(t *testing.T) {
	root := newProxyCommand()
	leaf, args, err := root.Find([]string{"run", "colab"})
	if err != nil || len(args) != 0 || leaf.Annotations["isolated-startup"] != "true" {
		t.Fatal("Colab proxy run must use isolated startup", err, args)
	}
	for _, name := range []string{"url", "token-file", "token", "colab-command"} {
		if leaf.Flags().Lookup(name) == nil {
			t.Fatal("missing flag", name)
		}
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"run", "colab", "--help"})
	must.NoErr(t, root.Execute())
	help := out.String()
	for _, want := range []string{"--url", "--token-file", "--colab-command", "TERM_LLM_COLAB_PROXY_URL", "TERM_LLM_COLAB_PROXY_TOKEN_FILE", "-f script.py"} {
		if !strings.Contains(help, want) {
			t.Fatalf("colab help missing %q:\n%s", want, help)
		}
	}

	// Rejects forbidden subcommands before any network or exec call.
	root = newProxyCommand()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"run", "colab", "--", "drivemount"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("drivemount was not rejected: %v", err)
	}
}

func TestProxyRunGHCommandFlagsHelpAndValidation(t *testing.T) {
	t.Setenv("GH_HOST", "")
	t.Setenv("TERM_LLM_GH_PROXY_ACTIVE", "")
	root := newProxyCommand()
	leaf, args, err := root.Find([]string{"run", "gh"})
	if err != nil || len(args) != 0 || leaf.Annotations["isolated-startup"] != "true" {
		t.Fatal("gh proxy run must use isolated startup", err, args)
	}
	for _, name := range []string{"url", "token-file", "token", "gh-command"} {
		if leaf.Flags().Lookup(name) == nil {
			t.Fatal("missing flag", name)
		}
	}

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"run", "gh", "--help"})
	must.NoErr(t, root.Execute())
	help := out.String()
	for _, want := range []string{
		"--url", "--token-file", "--token", "--gh-command",
		"TERM_LLM_GH_PROXY_URL", "TERM_LLM_GH_PROXY_TOKEN_FILE", "TERM_LLM_GH_PROXY_TOKEN",
		"proxy run gh -- pr list",
	} {
		if !strings.Contains(help, want) {
			t.Fatalf("gh help missing %q:\n%s", want, help)
		}
	}

	// Rejects unsafe auth subcommands and PAT tokens before any network or exec call.
	for _, tc := range []struct {
		args    []string
		wantSub string
	}{
		{[]string{"run", "gh", "auth", "login"}, "disabled"},
		{[]string{"run", "gh", "--", "auth", "setup-git"}, "disabled"},
		{[]string{"run", "gh", "--", "auth", "token"}, "disabled"},
		{[]string{"run", "gh", "--url", "https://proxy.example.test/github", "--token", "ghp_secret", "--", "pr", "list"}, "sk-tlp-"},
		{[]string{"run", "gh", "--url", "http://proxy.example.test/github", "--token", "sk-tlp-abc", "pr", "list"}, "HTTPS"},
	} {
		cmd := newProxyCommand()
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(tc.args)
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
			t.Fatalf("args %v -> err=%v, want substring %q", tc.args, err, tc.wantSub)
		}
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Verify SetInterspersed(false) passes native flags after subcommand, `--` passes
	// leading flags, and non-zero native exit returns a quiet ExitError.
	dir := t.TempDir()
	tok := "sk-tlp-" + strings.Repeat("c", 64)
	tokFile := filepath.Join(dir, "tok")
	must.NoErr(t, os.WriteFile(tokFile, []byte(tok+"\n"), 0o600))
	fakeGH := filepath.Join(dir, "gh")
	must.NoErr(t, os.WriteFile(fakeGH, []byte("#!/bin/sh\nprintf '%s|' \"$@\"\nexit 4\n"), 0o700))

	for _, tc := range []struct {
		name     string
		cliArgs  []string
		wantArgs string
	}{
		{
			name:     "interspersed false after subcommand",
			cliArgs:  []string{"run", "gh", "--url", "https://proxy.example.test/github", "--token-file", tokFile, "--gh-command", fakeGH, "pr", "list", "--state", "open", "--url", "native-val", "--help"},
			wantArgs: "pr|list|--state|open|--url|native-val|--help|",
		},
		{
			name:     "double dash forwards leading native flag",
			cliArgs:  []string{"run", "gh", "--url", "https://proxy.example.test/github", "--token-file", tokFile, "--gh-command", fakeGH, "--", "--version"},
			wantArgs: "--version|",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newProxyCommand()
			cmd.SilenceUsage = true
			cmd.SilenceErrors = true
			var stdout, stderr bytes.Buffer
			cmd.SetOut(&stdout)
			cmd.SetErr(&stderr)
			cmd.SetArgs(tc.cliArgs)
			err := cmd.Execute()
			var exitErr exitcode.ExitError
			if !errors.As(err, &exitErr) || exitErr.Code != 4 || exitErr.Message != "" {
				t.Fatalf("got err=%#v, want quiet ExitError{Code:4}", err)
			}
			if stdout.String() != tc.wantArgs {
				t.Fatalf("forwarded args = %q, want %q", stdout.String(), tc.wantArgs)
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr: %q", stderr.String())
			}
		})
	}
}
