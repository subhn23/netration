package backup

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Destination is one place off the server that backups are sent to.
type Destination struct {
	Name, Type, Folder string
	options            [][2]string
}

func (d Destination) option(key string) string {
	for _, o := range d.options {
		if o[0] == key {
			return o[1]
		}
	}
	return ""
}

// allowed lists the settings accepted for each type. rclone has others that run
// programs or read files on this machine, so nothing else gets through.
var allowed = map[string]string{
	"sftp":     "host user port pass key_pem key_file_pass host_key",
	"drive":    "client_id client_secret scope token root_folder_id team_drive",
	"dropbox":  "client_id client_secret token",
	"onedrive": "client_id client_secret token drive_id drive_type region tenant",
	"s3":       "provider access_key_id secret_access_key region endpoint location_constraint acl storage_class",
	"webdav":   "url vendor user pass bearer_token",
	"smb":      "host user port pass domain",
}

const defaultFolder = "netration-backups"

var nameRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// Parse reads destinations written as sections of an rclone configuration
// file, with two additions: folder, and host_key for sftp.
func Parse(text string) ([]Destination, error) {
	var out []Destination
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.ContainsFunc(line, func(r rune) bool { return unicode.IsControl(r) && r != '\t' }) {
			return nil, fmt.Errorf("line %d has a control character", n+1)
		}
		if strings.HasPrefix(line, "[") {
			name := strings.TrimSuffix(line[1:], "]")
			if !strings.HasSuffix(line, "]") || !nameRule.MatchString(name) {
				return nil, fmt.Errorf("line %d: a name is letters, digits, - and _ in [brackets]", n+1)
			}
			if slices.ContainsFunc(out, func(d Destination) bool { return d.Name == name }) {
				return nil, fmt.Errorf("%s is listed twice", name)
			}
			out = append(out, Destination{Name: name, Folder: defaultFolder})
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || len(out) == 0 {
			// The line itself may be a secret, so it is not repeated.
			return nil, fmt.Errorf("line %d: expected [name] and then key = value lines", n+1)
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		d := &out[len(out)-1]
		switch key {
		case "type":
			d.Type = value
		case "folder":
			d.Folder = strings.Trim(value, "/")
		default:
			d.options = append(d.options, [2]string{key, value})
		}
	}
	for _, d := range out {
		keys, ok := allowed[d.Type]
		if !ok {
			return nil, fmt.Errorf("%s: type must be sftp, drive, dropbox, onedrive, s3, webdav or smb", d.Name)
		}
		for _, o := range d.options {
			if !slices.Contains(strings.Fields(keys), o[0]) {
				return nil, fmt.Errorf("%s: the setting %q is not accepted for %s", d.Name, clip(o[0], 40), d.Type)
			}
		}
		if d.Folder == "" || slices.Contains(strings.Split(d.Folder, "/"), "..") {
			return nil, fmt.Errorf("%s: choose a folder", d.Name)
		}
		if d.Type == "sftp" {
			switch {
			case d.option("host") == "" || d.option("user") == "":
				return nil, errors.New(d.Name + ": sftp needs host and user")
			case d.option("pass") == "" && d.option("key_pem") == "":
				return nil, errors.New(d.Name + ": sftp needs pass or key_pem")
			// Without it, anything answering at that address would be trusted.
			case len(strings.Fields(d.option("host_key"))) < 2:
				return nil, errors.New(d.Name + ": sftp needs host_key, such as the output of ssh-keyscan without the host name")
			}
		}
	}
	return out, nil
}

// format writes destinations back in the form Parse reads.
func format(list []Destination) string {
	var b strings.Builder
	for _, d := range list {
		fmt.Fprintf(&b, "[%s]\ntype = %s\nfolder = %s\n", d.Name, d.Type, d.Folder)
		for _, o := range d.options {
			fmt.Fprintf(&b, "%s = %s\n", o[0], o[1])
		}
		b.WriteString("\n")
	}
	return b.String()
}

func clip(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
}
