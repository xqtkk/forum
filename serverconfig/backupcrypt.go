package serverconfig

import (
	"bufio"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Backups that leave the server are encrypted with AES-256-GCM in 1 MiB
// pieces (the STREAM construction): each piece has its own nonce made of a
// random prefix, its number and a "last piece" flag, so pieces cannot be
// reordered, dropped or cut off without the decryption failing. The key is
// BACKUP_ENCRYPTION_KEY: 32 random bytes in base64 (forum-manage
// -backup-key makes one). Without the key the copies cannot be read, so
// it must be kept somewhere else as well, such as a password manager.
//
// File layout: "FORUMBK1" | 7-byte nonce prefix | pieces, each the
// plaintext's length + 16 bytes of tag (the last one may be shorter).

const (
	backupMagic     = "FORUMBK1"
	backupChunkSize = 1 << 20
	backupPrefixLen = 7
)

var errBackupKey = errors.New("BACKUP_ENCRYPTION_KEY must be 32 random bytes in base64 (make one with: forum-manage -backup-key)")

// NewBackupKey returns a fresh key in the form BACKUP_ENCRYPTION_KEY takes.
func NewBackupKey() string {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(k)
}

// ParseBackupKey decodes BACKUP_ENCRYPTION_KEY.
func ParseBackupKey(text string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil || len(k) != 32 {
		return nil, errBackupKey
	}
	return k, nil
}

func backupNonce(prefix []byte, n uint32, last bool) []byte {
	nonce := make([]byte, 12)
	copy(nonce, prefix)
	binary.BigEndian.PutUint32(nonce[backupPrefixLen:], n)
	if last {
		nonce[11] = 1
	}
	return nonce
}

func backupAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// EncryptBackup writes an encrypted copy of src to dst.
func EncryptBackup(src, dst string, key []byte) error {
	aead, err := backupAEAD(key)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(out)
	prefix := make([]byte, backupPrefixLen)
	if _, err = rand.Read(prefix); err != nil {
		out.Close()
		return err
	}
	w.WriteString(backupMagic)
	w.Write(prefix)
	r := bufio.NewReaderSize(in, backupChunkSize)
	buf := make([]byte, backupChunkSize)
	sealed := make([]byte, 0, backupChunkSize+aead.Overhead())
	for n := uint32(0); ; n++ {
		if n == ^uint32(0) {
			out.Close()
			return errors.New("backup too large to encrypt")
		}
		got, readErr := io.ReadFull(r, buf)
		if readErr != nil && readErr != io.ErrUnexpectedEOF && readErr != io.EOF {
			out.Close()
			return readErr
		}
		// The piece is the last one when nothing follows it.
		last := readErr != nil
		if !last {
			if _, peekErr := r.Peek(1); peekErr == io.EOF {
				last = true
			}
		}
		sealed = aead.Seal(sealed[:0], backupNonce(prefix, n, last), buf[:got], nil)
		if _, err = w.Write(sealed); err != nil {
			out.Close()
			return err
		}
		if last {
			break
		}
	}
	if err = w.Flush(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// DecryptBackup restores an encrypted copy made by EncryptBackup.
func DecryptBackup(src, dst string, key []byte) error {
	aead, err := backupAEAD(key)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	r := bufio.NewReaderSize(in, backupChunkSize+64)
	head := make([]byte, len(backupMagic)+backupPrefixLen)
	if _, err = io.ReadFull(r, head); err != nil || string(head[:len(backupMagic)]) != backupMagic {
		return errors.New("not an encrypted forum backup")
	}
	prefix := head[len(backupMagic):]
	if _, err = os.Stat(dst); err == nil {
		return fmt.Errorf("%s already exists", dst)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	fail := func(e error) error {
		out.Close()
		os.Remove(dst)
		return e
	}
	w := bufio.NewWriter(out)
	buf := make([]byte, backupChunkSize+aead.Overhead())
	plain := make([]byte, 0, backupChunkSize)
	for n := uint32(0); ; n++ {
		got, readErr := io.ReadFull(r, buf)
		if readErr != nil && readErr != io.ErrUnexpectedEOF {
			return fail(errors.New("the backup is cut short"))
		}
		last := readErr != nil
		if !last {
			if _, peekErr := r.Peek(1); peekErr == io.EOF {
				last = true
			}
		}
		plain, err = aead.Open(plain[:0], backupNonce(prefix, n, last), buf[:got], nil)
		if err != nil {
			return fail(errors.New("wrong key, or the backup was changed or cut short"))
		}
		if _, err = w.Write(plain); err != nil {
			return fail(err)
		}
		if last {
			break
		}
	}
	if err = w.Flush(); err != nil {
		return fail(err)
	}
	return out.Close()
}
