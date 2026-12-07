package cloud

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ConfigPath returns the location of the optional config file:
// os.UserConfigDir()/clouds/config — e.g. ~/.config/clouds/config on Linux,
// ~/Library/Application Support/clouds/config on macOS,
// %AppData%\clouds\config on Windows.
func ConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "clouds", "config"), nil
}

// SaveDownloadDir updates only the download-dir setting in the user's Clouds
// config file, preserving any other options and comments. An empty path
// removes the setting.
func SaveDownloadDir(path, configPath string) error {
	return updateConfigKeys(configPath, map[string]string{"download-dir": path})
}

// SaveSshDefaults updates only the ssh-user and ssh-key settings in the
// user's Clouds config file, preserving any other options and comments. An
// empty value removes that setting, so the connect prompt falls back to the
// local ssh defaults. Only login names and key paths are stored — key
// contents are never read or written.
func SaveSshDefaults(user, key, configPath string) error {
	return updateConfigKeys(configPath, map[string]string{
		"ssh-user": user,
		"ssh-key":  key,
	})
}

// Bookmark is one saved view: a service to open plus the filter to apply.
type Bookmark struct {
	Name     string
	Provider string
	Service  string
	Filter   string
}

// SaveBookmarks rewrites the bookmark list in the config file as repeated
// `bookmark = name|provider|service|filter` lines, preserving every other
// line and comment. Values must be single-line and contain no '|'.
func SaveBookmarks(bs []Bookmark, configPath string) error {
	lines := make([]string, 0, len(bs))
	for _, bm := range bs {
		parts := []string{bm.Name, bm.Provider, bm.Service, bm.Filter}
		for _, p := range parts {
			if strings.ContainsAny(p, "|\r\n") {
				return fmt.Errorf("bookmark %q must not contain '|' or newlines", bm.Name)
			}
		}
		if strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" || strings.TrimSpace(parts[2]) == "" {
			return fmt.Errorf("bookmark needs a name, provider and service")
		}
		lines = append(lines, "bookmark = "+strings.Join(parts, "|"))
	}
	return rewriteConfigLines(configPath, func(canon string) bool { return canon == "bookmark" }, lines)
}

// rewriteConfigLines rewrites the config file without the lines whose key
// matches drop, appending appended lines at the end. Comments and every
// other line are preserved.
func rewriteConfigLines(configPath string, drop func(canonKey string) bool, appended []string) error {
	path, err := resolveConfigPath(configPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	out := make([]string, 0, len(lines)+len(appended))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if k, _, ok := strings.Cut(trimmed, "="); ok && drop(canonKey(k)) {
			continue
		}
		out = append(out, line)
	}
	out = append(out, appended...)
	return rewriteConfig(path, strings.Join(out, "\n")+"\n")
}

// resolveConfigPath maps an optional explicit config path to its absolute
// location, defaulting to ConfigPath().
func resolveConfigPath(configPath string) (string, error) {
	if configPath == "" {
		return ConfigPath()
	}
	abs, err := filepath.Abs(configPath)
	if err != nil {
		return "", err
	}
	return abs, nil
}

// rewriteConfig atomically writes content to configPath, creating the parent
// directory and the file (mode 0600) as needed.
func rewriteConfig(configPath, content string) error {
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(configPath), ".config-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, configPath)
}

// canonKey normalizes a config key so "-" and "_" spellings compare equal
// ("download-dir", "download_dir", "downloaddir" -> "downloaddir").
func canonKey(k string) string {
	return strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(strings.TrimSpace(k)))
}

// updateConfigKeys rewrites the config file, replacing or appending every
// key in updates and dropping the ones set to "", while preserving all other
// lines and comments. Keys match case-insensitively across "-" and "_"
// spellings; values must be single-line.
func updateConfigKeys(configPath string, updates map[string]string) error {
	for k, v := range updates {
		if strings.ContainsAny(v, "\r\n") {
			return fmt.Errorf("%s must be a single-line value", k)
		}
	}
	var names []string // canonical key names, in a deterministic order
	fileKey := make(map[string]string)
	val := make(map[string]string)
	for k, v := range updates {
		cn := canonKey(k)
		if _, seen := val[cn]; !seen {
			names = append(names, cn)
		}
		fileKey[cn] = k
		val[cn] = v
	}
	sort.Strings(names)
	path, err := resolveConfigPath(configPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	out := make([]string, 0, len(lines)+len(names))
	written := make(map[string]bool)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		k, _, ok := strings.Cut(trimmed, "=")
		if ok {
			cn := canonKey(k)
			if _, known := val[cn]; known {
				if !written[cn] && val[cn] != "" {
					out = append(out, fileKey[cn]+" = "+val[cn])
					written[cn] = true
				}
				continue
			}
		}
		out = append(out, line)
	}
	for _, cn := range names {
		if val[cn] != "" && !written[cn] {
			out = append(out, fileKey[cn]+" = "+val[cn])
		}
	}
	return rewriteConfig(path, strings.Join(out, "\n")+"\n")
}

// LoadConfig reads the config file from the default location. It is a thin
// wrapper over LoadConfigFrom; see there for the file format.
func LoadConfig() (Options, error) {
	path, err := ConfigPath()
	if err != nil {
		return Options{}, nil // no usable config dir; run on flags alone
	}
	return LoadConfigFrom(path)
}

// LoadConfigFrom reads the optional key=value config file at path into Options.
// A missing file is not an error (all fields stay zero). Lines starting
// with # or ; are comments. Recognized keys:
//
//	profile = prod
//	region = us-west-2
//	project = my-gcp-project
//	subscription = 00000000-0000-0000-0000-000000000000
//	download-dir = /data/s3
//	ssh-user = ubuntu
//	ssh-key = ~/.ssh/prod-key
//	all-regions = true
//	demo = false
//	bookmark = prod-ec2|aws|ec2|web-1   (repeated, one per saved view)
//
// Explicit command-line flags override the config file.
func LoadConfigFrom(path string) (Options, error) {
	var o Options
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return o, nil
		}
		return o, err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(strings.ToLower(k))
		v = strings.TrimSpace(v)
		switch k {
		case "profile":
			o.Profile = v
		case "region":
			o.Region = v
		case "project":
			o.Project = v
		case "subscription":
			o.Subscription = v
		case "bookmark":
			if bm, ok := parseBookmark(v); ok {
				o.Bookmarks = append(o.Bookmarks, bm)
			}
		case "download-dir", "download_dir", "downloaddir":
			o.DownloadDir = v
		case "ssh-user", "ssh_user", "sshuser":
			o.SshUser = v
		case "ssh-key", "ssh_key", "sshkey":
			o.SshKey = v
		case "all-regions", "all_regions", "allregions":
			o.AllRegions = parseConfigBool(v)
		case "demo":
			o.Demo = parseConfigBool(v)
		}
	}
	return o, nil
}

func parseConfigBool(v string) bool {
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// parseBookmark decodes one `bookmark = name|provider|service|filter` value
// into a Bookmark. The filter part is optional.
func parseBookmark(v string) (Bookmark, bool) {
	parts := strings.Split(v, "|")
	if len(parts) < 3 {
		return Bookmark{}, false
	}
	bm := Bookmark{
		Name:     strings.TrimSpace(parts[0]),
		Provider: strings.ToLower(strings.TrimSpace(parts[1])),
		Service:  strings.ToLower(strings.TrimSpace(parts[2])),
	}
	if len(parts) > 3 {
		bm.Filter = strings.TrimSpace(strings.Join(parts[3:], "|"))
	}
	if bm.Name == "" || bm.Provider == "" || bm.Service == "" {
		return Bookmark{}, false
	}
	return bm, true
}
