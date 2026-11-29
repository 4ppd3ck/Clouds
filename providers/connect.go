// Connect helpers shared by the providers: the preflight checks and argument
// building behind the `x` (ssh) and `X` (Session Manager) keys. Every check
// returns a plain-language reason when a connection cannot start.
package providers

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/aws/smithy-go"

	"clouds/cloud"
)

// checkInstanceState rejects connections to instances that are not running,
// whatever the provider's state vocabulary.
func checkInstanceState(state string) error {
	switch strings.ToLower(state) {
	case "running":
		return nil
	case "", "-":
		return fmt.Errorf("instance state is unknown — cannot start a connection")
	default:
		return fmt.Errorf("instance is %s — start it before connecting", state)
	}
}

// sshHost picks the address plain ssh connects to: the public IP when there
// is one, else the private IP (reachable only from inside the VPC/VPN).
// private reports that fallback case. An error means there is no address.
func sshHost(pub, priv string) (host string, private bool, err error) {
	if pub != "" && pub != "-" {
		return pub, false, nil
	}
	if priv != "" && priv != "-" {
		return priv, true, nil
	}
	return "", false, fmt.Errorf("no reachable address — the instance has no public or private IP; try Session Manager (X)")
}

// checkKeyFile validates the user-selected private key path, resolving a
// leading ~ to the home directory. The file is never opened — only its
// presence is confirmed, and its path is the only thing that ever leaves
// this process (it is passed to the local ssh client).
func checkKeyFile(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("could not resolve home directory: %v", err)
		}
		if path == "~" {
			path = home
		} else {
			path = filepath.Join(home, strings.TrimLeft(path[1:], `/\\`))
		}
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("key file not found: %s", path)
	}
	return path, nil
}

// sshArgs builds the ssh invocation: a short connect timeout so unreachable
// hosts fail fast, an explicit identity file when given, and the destination.
// An empty user or key falls back to ssh's own defaults (agent, ~/.ssh/config).
func sshArgs(user, key, host string) []string {
	args := []string{"-o", "ConnectTimeout=10"}
	if key != "" {
		args = append(args, "-i", key)
	}
	dest := host
	if user != "" {
		dest = user + "@" + host
	}
	return append(args, dest)
}

// buildSsh runs the plain-ssh preflight checks (state, address, local
// client, key file) and returns the ssh command arguments plus the
// status-bar title. The caller decides what to exec — real ssh, or the demo
// stand-in.
func buildSsh(state, pub, priv, user, key string) (args []string, title string, err error) {
	if err := checkInstanceState(state); err != nil {
		return nil, "", err
	}
	host, private, err := sshHost(pub, priv)
	if err != nil {
		return nil, "", err
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		return nil, "", fmt.Errorf("ssh client not found in PATH — install OpenSSH or add it to PATH")
	}
	if key, err = checkKeyFile(key); err != nil {
		return nil, "", err
	}
	args = sshArgs(user, key, host)
	title = "ssh " + args[len(args)-1]
	if private {
		title += " (private IP — reachable only from within the VPC/VPN)"
	}
	return args, title, nil
}

// ssmStartError translates an SSM StartSession failure into the reason the
// session cannot start.
func ssmStartError(err error) error {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		switch ae.ErrorCode() {
		case "AccessDeniedException":
			return fmt.Errorf("AWS identity lacks ssm:StartSession — grant ssm:StartSession and ssmmessages access for this instance")
		case "InvalidTargetException", "InstanceDoesNotExistException", "InstanceNotConnectedException":
			return fmt.Errorf("instance is not SSM-managed — enable the SSM Agent and attach a managed instance profile (AmazonSSMManagedInstanceCore)")
		}
	}
	return err
}

// demoSession builds the --demo stand-in for a real remote session: an
// interactive local shell behind a banner, so the whole connect flow —
// prompting, terminal handover and restore — can be exercised without
// touching any cloud.
func demoSession(kind, name, id string) *cloud.ExecSpec {
	title := fmt.Sprintf("demo %s session for %s (%s)", kind, name, id)
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/k", fmt.Sprintf("echo demo %s session for %s (%s) - type exit to return to clouds", kind, name, id))
	} else {
		script := fmt.Sprintf(`printf '\nDemo %s session for %s (%s) — type exit to return to clouds.\n\n'; exec "${SHELL:-/bin/sh}"`, kind, name, id)
		cmd = exec.Command("/bin/sh", "-c", script)
	}
	return &cloud.ExecSpec{Title: title, Cmd: cmd}
}
