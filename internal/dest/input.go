package dest

import (
	"errors"
	"fmt"
	"net"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ragequitninja/unrest/internal/refuse"
	"github.com/ragequitninja/unrest/internal/restic"
)

// Input is the contract's DestinationInput.
type Input struct {
	Name         string             `json:"name"`
	Kind         Kind               `json:"kind"`
	Disk         *DiskDetails       `json:"disk,omitempty"`
	S3           *S3Details         `json:"s3,omitempty"`
	SSH          *SSHDetails        `json:"ssh,omitempty"`
	PackSize     int                `json:"pack_size,omitempty"`
	Compression  restic.Compression `json:"compression,omitempty"`
	ExtraOptions string             `json:"extra_options"`
}

// NewInput is the contract's NewDestination.
type NewInput struct {
	Input
	// RecoveryKey connects to the backup already there.
	RecoveryKey string `json:"recovery_key,omitempty"`
}

type DiskDetails struct {
	// Place is where the pool or disk is mounted.
	Place      string `json:"place"`
	Folder     string `json:"folder"`
	Label      string `json:"label,omitempty"`
	USB        bool   `json:"usb,omitempty"`
	FileSystem string `json:"file_system,omitempty"`
}

// S3 connections.
const (
	ConnHTTPS = "https"
	ConnOwn   = "own_certificate"
	ConnHTTP  = "http"
)

type S3Details struct {
	Provider        string `json:"provider"`
	Address         string `json:"address"`
	Bucket          string `json:"bucket"`
	Folder          string `json:"folder"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	SecretSet       bool   `json:"secret_set,omitempty"`
	Region          string `json:"region,omitempty"`
	Connection      string `json:"connection"`
	Fingerprint     string `json:"fingerprint,omitempty"`
}

type SSHDetails struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Folder      string `json:"folder"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

var (
	packSizes    = []int{8, 16, 32, 64, 128}
	compressions = []restic.Compression{restic.CompressionAuto, restic.CompressionMax, restic.CompressionOff}
	providers    = []string{"aws", "b2", "wasabi", "r2", "other"}
)

// clean checks in and puts it in the form it is kept in: defaults filled
// in, what the daemon sets cleared.
func (in *Input) clean() error {
	in.Name = strings.TrimSpace(in.Name)
	switch n := utf8.RuneCountInString(in.Name); {
	case n == 0:
		return refuse.Invalid("Give it a name.")
	case n > 60:
		return refuse.Invalid("The name is too long: 60 characters at most.")
	}
	if in.PackSize == 0 {
		in.PackSize = 32
	}
	if !slices.Contains(packSizes, in.PackSize) {
		return refuse.Invalid("The pack size is 8, 16, 32, 64 or 128 MB.")
	}
	if in.Compression == "" {
		in.Compression = restic.CompressionAuto
	}
	if !slices.Contains(compressions, in.Compression) {
		return refuse.Invalid("Compression is automatic, maximum or off.")
	}
	in.ExtraOptions = strings.TrimSpace(in.ExtraOptions)
	if len(in.ExtraOptions) > 1000 {
		return refuse.Invalid("The extra options are too long: 1,000 characters at most.")
	}
	if _, err := restic.SplitOptions(in.ExtraOptions); err != nil {
		var oe *restic.OptionError
		if errors.As(err, &oe) && oe.Taken {
			return refuse.Invalid(oe.Option + " is set by this server itself, so it can't be an extra option.")
		}
		if errors.As(err, &oe) {
			return refuse.Invalid(oe.Option + " isn't one of the options restic takes for every command.")
		}
		return refuse.Invalid(err.Error())
	}
	kinds := map[Kind]bool{Disk: in.Disk != nil, S3: in.S3 != nil, SSH: in.SSH != nil}
	if _, ok := kinds[in.Kind]; !ok {
		return refuse.Invalid("A destination is a disk, S3 storage or a server over SSH.")
	}
	for k, set := range kinds {
		if set != (k == in.Kind) {
			return refuse.Invalid("Fill in where it is, for its kind only.")
		}
	}
	switch in.Kind {
	case Disk:
		return in.Disk.clean()
	case S3:
		return in.S3.clean()
	}
	return in.SSH.clean()
}

func (d *DiskDetails) clean() error {
	d.Label, d.USB, d.FileSystem = "", false, ""
	if !filepath.IsAbs(d.Place) || filepath.Clean(d.Place) != d.Place {
		return refuse.Invalid("Choose a pool or a disk.")
	}
	f := path.Clean("/" + strings.TrimSpace(d.Folder))[1:]
	if f == "" {
		return refuse.Invalid("Choose a folder on it.")
	}
	d.Folder = f
	return nil
}

func (d *S3Details) clean() error {
	d.SecretSet = false
	if !slices.Contains(providers, d.Provider) {
		return refuse.Invalid("Choose the provider, or MinIO or another.")
	}
	a := strings.TrimSpace(d.Address)
	a = strings.TrimPrefix(strings.TrimPrefix(a, "https://"), "http://")
	a = strings.TrimSuffix(a, "/")
	if a == "" || strings.ContainsAny(a, "/ @?#") {
		return refuse.Invalid("The address is a name such as s3.example.com, with :port if it needs one.")
	}
	d.Address = a
	d.Bucket = strings.TrimSpace(d.Bucket)
	if d.Bucket == "" || strings.ContainsAny(d.Bucket, "/ ") {
		return refuse.Invalid("Fill in the bucket's name.")
	}
	d.Folder = strings.Trim(strings.TrimSpace(d.Folder), "/")
	d.AccessKeyID = strings.TrimSpace(d.AccessKeyID)
	if d.AccessKeyID == "" {
		return refuse.Invalid("Fill in the access key.")
	}
	d.SecretAccessKey = strings.TrimSpace(d.SecretAccessKey)
	d.Region = strings.TrimSpace(d.Region)
	if d.Connection == "" {
		d.Connection = ConnHTTPS
	}
	if !slices.Contains([]string{ConnHTTPS, ConnOwn, ConnHTTP}, d.Connection) {
		return refuse.Invalid("The connection is HTTPS, its own certificate or HTTP.")
	}
	if d.Connection != ConnHTTPS && d.Provider != "other" {
		return refuse.Invalid("Only MinIO or another can use a certificate of its own or HTTP.")
	}
	if d.Connection != ConnOwn {
		d.Fingerprint = ""
	}
	return nil
}

func (d *SSHDetails) clean() error {
	d.Host = strings.TrimSpace(d.Host)
	if d.Host == "" || strings.ContainsAny(d.Host, " @/") || strings.HasPrefix(d.Host, "-") {
		return refuse.Invalid("Fill in the server's name or address.")
	}
	if d.Port == 0 {
		d.Port = 22
	}
	if d.Port < 1 || d.Port > 65535 {
		return refuse.Invalid("The port is a number from 1 to 65535.")
	}
	d.User = strings.TrimSpace(d.User)
	if d.User == "" || strings.ContainsAny(d.User, " @:/") || strings.HasPrefix(d.User, "-") {
		return refuse.Invalid("Fill in the user to sign in as.")
	}
	d.Folder = strings.TrimSpace(d.Folder)
	if d.Folder == "" {
		return refuse.Invalid("Fill in the folder on that server.")
	}
	d.Folder = path.Clean(d.Folder)
	return nil
}

func (d *SSHDetails) addr() string { return net.JoinHostPort(d.Host, strconv.Itoa(d.Port)) }

// clone copies in, so that what is kept doesn't share details with the
// caller.
func (in Input) clone() Input {
	if in.Disk != nil {
		d := *in.Disk
		in.Disk = &d
	}
	if in.S3 != nil {
		d := *in.S3
		in.S3 = &d
	}
	if in.SSH != nil {
		d := *in.SSH
		in.SSH = &d
	}
	return in
}

// where is what makes two destinations the same place.
func (in *Input) where() string {
	switch in.Kind {
	case Disk:
		return "disk " + filepath.Join(in.Disk.Place, in.Disk.Folder)
	case S3:
		return fmt.Sprintf("s3 %s/%s/%s", strings.ToLower(in.S3.Address), in.S3.Bucket, in.S3.Folder)
	}
	return fmt.Sprintf("ssh %s %s", strings.ToLower(in.SSH.addr()), in.SSH.Folder)
}

// slug makes an id from a name: lower case letters, digits and dashes.
func slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		} else {
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	if b.Len() == 0 {
		return "destination"
	}
	return b.String()
}
