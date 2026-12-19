package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The daemon runs as the user, never as root: a launchd agent on macOS
// (~/Library/LaunchAgents) or a systemd user unit on Linux (~/.config/systemd/user).
// install writes the file and prints the commands to start and stop it; it does not
// run them.

const launchdLabel = "io.github.jasonmimick.niceday"

// servicePath is where the service file goes for goos under home.
func servicePath(goos, home string) (string, error) {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), nil
	case "linux":
		cfg := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(cfg) {
			cfg = filepath.Join(home, ".config")
		}
		return filepath.Join(cfg, "systemd", "user", "niceday.service"), nil
	}
	return "", fmt.Errorf("daemon install supports macOS and Linux, not %s", goos)
}

func checkArgs(args []string) error {
	for _, a := range args {
		for _, r := range a {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("argument %q contains a control character", a)
			}
		}
	}
	return nil
}

func xmlText(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

// launchdPlist is a launchd agent that runs argv at login and restarts it if it fails.
func launchdPlist(argv []string, home, path string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchdLabel + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, a := range argv {
		b.WriteString("\t\t<string>" + xmlText(a) + "</string>\n")
	}
	nd := filepath.Join(home, ".niceday")
	b.WriteString(`	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>60</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>LowPriorityIO</key>
	<true/>
	<key>Nice</key>
	<integer>10</integer>
	<key>WorkingDirectory</key>
	<string>` + xmlText(home) + `</string>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>` + xmlText(path) + `</string>
	</dict>
	<key>StandardOutPath</key>
	<string>` + xmlText(filepath.Join(nd, "daemon.stdout")) + `</string>
	<key>StandardErrorPath</key>
	<string>` + xmlText(filepath.Join(nd, "daemon.stderr")) + `</string>
</dict>
</plist>
`)
	return b.String()
}

// systemdQuote quotes one word for ExecStart=: double quotes, with backslash and
// double quote escaped, and % and $ doubled so systemd does not expand them.
func systemdQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$").Replace(s)
	return `"` + s + `"`
}

// systemdEnvQuote quotes one assignment for Environment=, which expands % but not $.
func systemdEnvQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s)
	return `"` + s + `"`
}

func systemdUnit(argv []string, home, path string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		q[i] = systemdQuote(a)
	}
	return `[Unit]
Description=Nice Day Repo daemon: cleans up after coding agents
Documentation=https://github.com/jasonmimick/nice-day-repo

[Service]
Type=simple
ExecStart=` + strings.Join(q, " ") + `
WorkingDirectory=~
Environment=` + systemdEnvQuote("PATH="+path) + `
Restart=on-failure
RestartSec=60
Nice=10
IOSchedulingClass=idle

[Install]
WantedBy=default.target
`
}

// installService writes the service file for goos and returns its path and the
// commands to start and stop it.
func installService(goos, home string, argv []string) (path, help string, err error) {
	if err := checkArgs(append(argv, home)); err != nil {
		return "", "", err
	}
	path, err = servicePath(goos, home)
	if err != nil {
		return "", "", err
	}
	envPath := os.Getenv("PATH")
	if envPath == "" {
		envPath = "/usr/local/bin:/usr/bin:/bin"
	}
	if err := checkArgs([]string{envPath}); err != nil {
		return "", "", err
	}
	if goos == "linux" {
		for _, a := range argv {
			// A lone ";" separates commands in ExecStart=, quoted or not in some
			// systemd versions.
			if a == ";" {
				return "", "", fmt.Errorf(`argument ";" can't go in a systemd unit`)
			}
		}
	}
	var content string
	if goos == "darwin" {
		content = launchdPlist(argv, home, envPath)
		help = fmt.Sprintf(`Start:   launchctl bootstrap gui/$(id -u) %[1]s
Stop:    launchctl bootout gui/$(id -u)/%[2]s
Restart: launchctl kickstart -k gui/$(id -u)/%[2]s
Status:  niceday ctl status`, path, launchdLabel)
	} else {
		content = systemdUnit(argv, home, envPath)
		help = `Start:   systemctl --user daemon-reload && systemctl --user enable --now niceday.service
Stop:    systemctl --user disable --now niceday.service
Status:  niceday ctl status   (or systemctl --user status niceday.service)
To keep it running while you are logged out: loginctl enable-linger $USER`
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Join(home, ".niceday"), 0o700); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(path+".new", []byte(content), 0o644); err != nil {
		return "", "", err
	}
	if err := os.Rename(path+".new", path); err != nil {
		return "", "", err
	}
	return path, help + "\nLog:     " + filepath.Join(home, ".niceday", "daemon.log"), nil
}

func uninstallService(goos, home string) (path, help string, err error) {
	path, err = servicePath(goos, home)
	if err != nil {
		return "", "", err
	}
	if goos == "darwin" {
		help = fmt.Sprintf("If it is running, stop it first: launchctl bootout gui/$(id -u)/%s", launchdLabel)
	} else {
		help = "If it is running, stop it first: systemctl --user disable --now niceday.service\nThen: systemctl --user daemon-reload"
	}
	if err := os.Remove(path); err != nil {
		return path, help, err
	}
	return path, help, nil
}
