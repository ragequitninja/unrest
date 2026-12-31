package dest

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Sheet is the contract's RecoverySheet: what someone needs to get the
// backups back on any computer.
type Sheet struct {
	Printed         time.Time     `json:"printed"`
	Server          string        `json:"server"`
	Destination     Destination   `json:"destination"`
	RecoveryKey     string        `json:"recovery_key"`
	SecretAccessKey string        `json:"secret_access_key,omitempty"`
	Repository      string        `json:"repository"`
	Backups         []SheetBackup `json:"backups"`
	Tag             string        `json:"tag"`
}

type SheetBackup struct {
	Name       string `json:"name"`
	CopiedFrom string `json:"copied_from,omitempty"`
}

// Sheet returns a destination's recovery sheet, its secret key masked
// unless secret.
func (s *Store) Sheet(id string, secret bool) (Sheet, error) {
	key, err := s.RecoveryKey(id)
	if err != nil {
		return Sheet{}, err
	}
	s.mu.Lock()
	r, err := s.find(id)
	if err != nil {
		s.mu.Unlock()
		return Sheet{}, err
	}
	sh := Sheet{Printed: s.o.Now().UTC(), Server: s.o.Server, Destination: s.view(r), RecoveryKey: key, Repository: resticRepo(r), Backups: []SheetBackup{}}
	var using []Using
	if s.o.Jobs != nil {
		using = s.o.Jobs.Using(id)
	}
	for _, u := range using {
		b := SheetBackup{Name: u.Name}
		if from, err := s.find(u.From); u.From != "" && err == nil {
			b.CopiedFrom = from.Name
		}
		sh.Backups = append(sh.Backups, b)
	}
	s.mu.Unlock()
	sh.Tag = "backup:<name>"
	if len(using) > 0 {
		sh.Tag = "backup:" + using[0].BackupID
	}
	if r.Kind == S3 {
		repo, err := s.repo(r)
		if err != nil {
			return Sheet{}, err
		}
		sh.SecretAccessKey = repo.S3.SecretKey
		if !secret {
			sh.SecretAccessKey = mask(sh.SecretAccessKey)
		}
	}
	return sh, nil
}

// mask keeps the first four and last three characters of a secret, enough
// to tell one key from another.
func mask(secret string) string {
	n := utf8.RuneCountInString(secret)
	if n <= 10 {
		return strings.Repeat("·", n)
	}
	r := []rune(secret)
	return string(r[:4]) + strings.Repeat("·", n-7) + string(r[n-3:])
}

// resticRepo is what restic's -r takes to reach r from another computer; a
// disk's is its path here, as where that computer mounts it isn't known.
func resticRepo(r *record) string {
	switch r.Kind {
	case S3:
		scheme := "https"
		if r.S3.Connection == ConnHTTP {
			scheme = "http"
		}
		loc := fmt.Sprintf("s3:%s://%s/%s", scheme, r.S3.Address, r.S3.Bucket)
		if r.S3.Folder != "" {
			loc += "/" + r.S3.Folder
		}
		return loc
	case SSH:
		if r.SSH.Port == 22 && !strings.Contains(r.SSH.Host, ":") {
			return fmt.Sprintf("sftp:%s@%s:%s", r.SSH.User, r.SSH.Host, r.SSH.Folder)
		}
		return fmt.Sprintf("sftp://%s@%s/%s", r.SSH.User, net.JoinHostPort(r.SSH.Host, strconv.Itoa(r.SSH.Port)), r.SSH.Folder)
	}
	return r.dir()
}
