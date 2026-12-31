package dest

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"golang.org/x/crypto/ssh"
)

// sftpClient speaks just enough SFTP, version 3, for what restic can't do:
// folders, a small file written and read back, a folder's entries, removing
// a file and the room left. One request at a time.
type sftpClient struct {
	session *ssh.Session
	w       io.WriteCloser
	r       io.Reader
	id      uint32
	statvfs bool
}

const (
	fxpInit          = 1
	fxpVersion       = 2
	fxpOpen          = 3
	fxpClose         = 4
	fxpRead          = 5
	fxpWrite         = 6
	fxpOpendir       = 11
	fxpReaddir       = 12
	fxpRemove        = 13
	fxpMkdir         = 14
	fxpStat          = 17
	fxpStatus        = 101
	fxpHandle        = 102
	fxpData          = 103
	fxpName          = 104
	fxpAttrs         = 105
	fxpExtended      = 200
	fxpExtendedReply = 201

	fxfRead  = 0x01
	fxfWrite = 0x02
	fxfCreat = 0x08
	fxfTrunc = 0x10

	attrSize     = 0x01
	attrUIDGID   = 0x02
	attrPerms    = 0x04
	attrTimes    = 0x08
	attrExtended = 0x80000000

	fxEOF        = 1
	fxNoSuchFile = 2
	fxDenied     = 3
)

// sftpError is a request the server refused.
type sftpError struct {
	code uint32
	msg  string
}

func (e *sftpError) Error() string { return fmt.Sprintf("sftp: %s (%d)", e.msg, e.code) }

func (e *sftpError) Is(target error) bool {
	return e.code == fxNoSuchFile && target == fs.ErrNotExist || e.code == fxDenied && target == fs.ErrPermission
}

func openSFTP(c *ssh.Client) (*sftpClient, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	w, err := sess.StdinPipe()
	if err != nil {
		return nil, err
	}
	r, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := sess.RequestSubsystem("sftp"); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("sftp: %w", err)
	}
	f := &sftpClient{session: sess, w: w, r: r}
	if err := f.send(fxpInit, u32(3)); err != nil {
		f.close()
		return nil, err
	}
	typ, body, err := f.recv()
	if err != nil || typ != fxpVersion || len(body) < 4 {
		f.close()
		return nil, fmt.Errorf("sftp: no version from the server: %w", err)
	}
	for b := body[4:]; len(b) > 0; {
		var name []byte
		if name, b, err = str(b); err != nil {
			break
		}
		if _, b, err = str(b); err != nil {
			break
		}
		if string(name) == "statvfs@openssh.com" {
			f.statvfs = true
		}
	}
	return f, nil
}

func (f *sftpClient) close() {
	_ = f.w.Close()
	_ = f.session.Close()
}

func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }

func sstr(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...)
}

func str(b []byte) ([]byte, []byte, error) {
	if len(b) < 4 {
		return nil, nil, io.ErrUnexpectedEOF
	}
	n := binary.BigEndian.Uint32(b)
	if uint32(len(b)-4) < n {
		return nil, nil, io.ErrUnexpectedEOF
	}
	return b[4 : 4+n], b[4+n:], nil
}

func (f *sftpClient) send(typ byte, payload []byte) error {
	p := binary.BigEndian.AppendUint32(nil, uint32(len(payload)+1))
	p = append(p, typ)
	_, err := f.w.Write(append(p, payload...))
	return err
}

func (f *sftpClient) recv() (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(f.r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:4])
	if n < 1 || n > 1<<20 {
		return 0, nil, errors.New("sftp: a packet too large")
	}
	body := make([]byte, n-1)
	if _, err := io.ReadFull(f.r, body); err != nil {
		return 0, nil, err
	}
	return hdr[4], body, nil
}

// call sends a request and returns the answer's type and what follows its
// id; a status other than OK is an error.
func (f *sftpClient) call(typ byte, payload []byte) (byte, []byte, error) {
	f.id++
	if err := f.send(typ, append(u32(f.id), payload...)); err != nil {
		return 0, nil, err
	}
	rt, body, err := f.recv()
	if err != nil {
		return 0, nil, err
	}
	if len(body) < 4 || binary.BigEndian.Uint32(body) != f.id {
		return 0, nil, errors.New("sftp: an answer out of order")
	}
	body = body[4:]
	if rt == fxpStatus {
		if len(body) < 4 {
			return 0, nil, io.ErrUnexpectedEOF
		}
		code := binary.BigEndian.Uint32(body)
		if code == 0 {
			return rt, nil, nil
		}
		msg, _, _ := str(body[4:])
		return rt, nil, &sftpError{code: code, msg: string(msg)}
	}
	return rt, body, nil
}

func perms(mode uint32) []byte { return append(u32(attrPerms), u32(mode)...) }

func (f *sftpClient) mkdir(p string, mode uint32) error {
	_, _, err := f.call(fxpMkdir, append(sstr(nil, p), perms(mode)...))
	return err
}

// mkdirAll makes p and the folders above it that aren't there.
func (f *sftpClient) mkdirAll(p string) error {
	if p == "" || p == "." || p == "/" || f.exists(p) {
		return nil
	}
	if err := f.mkdirAll(path.Dir(p)); err != nil {
		return err
	}
	if err := f.mkdir(p, 0o700); err != nil && !f.exists(p) {
		return err
	}
	return nil
}

func (f *sftpClient) exists(p string) bool {
	_, _, err := f.call(fxpStat, sstr(nil, p))
	return err == nil
}

func (f *sftpClient) handle(typ byte, payload []byte) (string, error) {
	rt, body, err := f.call(typ, payload)
	if err != nil {
		return "", err
	}
	h, _, err := str(body)
	if rt != fxpHandle || err != nil {
		return "", errors.New("sftp: no handle")
	}
	return string(h), nil
}

func (f *sftpClient) closeHandle(h string) error {
	_, _, err := f.call(fxpClose, sstr(nil, h))
	return err
}

func (f *sftpClient) writeFile(p string, data []byte, mode uint32) error {
	h, err := f.handle(fxpOpen, append(append(sstr(nil, p), u32(fxfWrite|fxfCreat|fxfTrunc)...), perms(mode)...))
	if err != nil {
		return err
	}
	for off := 0; off < len(data); off += 32 << 10 {
		chunk := data[off:min(off+32<<10, len(data))]
		req := binary.BigEndian.AppendUint64(sstr(nil, h), uint64(off))
		if _, _, err := f.call(fxpWrite, sstr(req, string(chunk))); err != nil {
			_ = f.closeHandle(h)
			return err
		}
	}
	return f.closeHandle(h)
}

func (f *sftpClient) readFile(p string) ([]byte, error) {
	h, err := f.handle(fxpOpen, append(append(sstr(nil, p), u32(fxfRead)...), u32(0)...))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.closeHandle(h) }()
	var out []byte
	for {
		req := binary.BigEndian.AppendUint64(sstr(nil, h), uint64(len(out)))
		rt, body, err := f.call(fxpRead, append(req, u32(32<<10)...))
		var se *sftpError
		if errors.As(err, &se) && se.code == fxEOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		data, _, err := str(body)
		if rt != fxpData || err != nil {
			return nil, errors.New("sftp: no data")
		}
		out = append(out, data...)
		if len(out) > 1<<20 {
			return nil, errors.New("sftp: the file is too large")
		}
	}
}

func (f *sftpClient) remove(p string) error {
	_, _, err := f.call(fxpRemove, sstr(nil, p))
	return err
}

// names are the entries of folder p, none when it isn't there.
func (f *sftpClient) names(p string) ([]string, error) {
	h, err := f.handle(fxpOpendir, sstr(nil, p))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.closeHandle(h) }()
	var out []string
	for {
		rt, body, err := f.call(fxpReaddir, sstr(nil, h))
		var se *sftpError
		if errors.As(err, &se) && se.code == fxEOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if rt != fxpName || len(body) < 4 {
			return nil, errors.New("sftp: no names")
		}
		k := binary.BigEndian.Uint32(body)
		b := body[4:]
		for range k {
			var name []byte
			if name, b, err = str(b); err != nil {
				return nil, err
			}
			if _, b, err = str(b); err != nil {
				return nil, err
			}
			if b, err = skipAttrs(b); err != nil {
				return nil, err
			}
			if s := string(name); !strings.HasPrefix(s, ".") {
				out = append(out, s)
			}
		}
	}
}

func skipAttrs(b []byte) ([]byte, error) {
	if len(b) < 4 {
		return nil, io.ErrUnexpectedEOF
	}
	flags := binary.BigEndian.Uint32(b)
	n := 4
	for _, f := range []struct {
		bit  uint32
		size int
	}{{attrSize, 8}, {attrUIDGID, 8}, {attrPerms, 4}, {attrTimes, 8}} {
		if flags&f.bit != 0 {
			n += f.size
		}
	}
	if len(b) < n {
		return nil, io.ErrUnexpectedEOF
	}
	b = b[n:]
	if flags&attrExtended != 0 {
		if len(b) < 4 {
			return nil, io.ErrUnexpectedEOF
		}
		k := binary.BigEndian.Uint32(b)
		b = b[4:]
		var err error
		for range 2 * k {
			if _, b, err = str(b); err != nil {
				return nil, err
			}
		}
	}
	return b, nil
}

// free is the room left on the file system holding p, false when the
// server can't say.
func (f *sftpClient) free(p string) (int64, bool) {
	if !f.statvfs {
		return 0, false
	}
	rt, body, err := f.call(fxpExtended, sstr(sstr(nil, "statvfs@openssh.com"), p))
	if err != nil || rt != fxpExtendedReply || len(body) < 40 {
		return 0, false
	}
	frsize := binary.BigEndian.Uint64(body[8:])
	bavail := binary.BigEndian.Uint64(body[32:])
	return int64(frsize * bavail), true
}
