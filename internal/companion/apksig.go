//go:build companion

package companion

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
)

// The APK Signature Scheme blocks that carry the signer's certificate: v3, then v2.
const (
	apkSigV2 = 0x7109871a
	apkSigV3 = 0xf05368c0
)

// apkSigner is the SHA-256 of an APK's first signer certificate, from its v3 or v2
// signature block. Android only updates an app with an APK of the same signer.
func apkSigner(path string) ([32]byte, error) {
	var none [32]byte
	f, err := os.Open(path)
	if err != nil {
		return none, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return none, err
	}
	cdOffset, err := centralDirectoryOffset(f, info.Size())
	if err != nil {
		return none, err
	}
	block, err := signingBlock(f, cdOffset)
	if err != nil {
		return none, err
	}
	for _, id := range []uint32{apkSigV3, apkSigV2} {
		if value, ok := blockPair(block, id); ok {
			cert, err := firstCertificate(value)
			if err != nil {
				return none, err
			}
			return sha256.Sum256(cert), nil
		}
	}
	return none, errors.New("no v2 or v3 signature")
}

// centralDirectoryOffset reads the End of Central Directory record (no ZIP64: APKs
// stay well under 4 GiB).
func centralDirectoryOffset(f io.ReaderAt, size int64) (int64, error) {
	const eocdMin = 22
	tail := min(int64(eocdMin+0xffff), size)
	buf := make([]byte, tail)
	if _, err := f.ReadAt(buf, size-tail); err != nil {
		return 0, err
	}
	for i := len(buf) - eocdMin; i >= 0; i-- {
		if binary.LittleEndian.Uint32(buf[i:]) == 0x06054b50 {
			return int64(binary.LittleEndian.Uint32(buf[i+16:])), nil
		}
	}
	return 0, errors.New("not a zip file")
}

// signingBlock is the APK Signing Block's id-value pairs, just before the central directory.
func signingBlock(f io.ReaderAt, cdOffset int64) ([]byte, error) {
	if cdOffset < 32 {
		return nil, errors.New("no signing block")
	}
	footer := make([]byte, 24)
	if _, err := f.ReadAt(footer, cdOffset-24); err != nil {
		return nil, err
	}
	if string(footer[8:]) != "APK Sig Block 42" {
		return nil, errors.New("no signing block")
	}
	size := int64(binary.LittleEndian.Uint64(footer))
	// The block: its size (not counting this first field), the pairs, the size again, the magic.
	if size < 24 || size > cdOffset-8 || size > 64<<20 {
		return nil, errors.New("bad signing block")
	}
	pairs := make([]byte, size-24)
	if _, err := f.ReadAt(pairs, cdOffset-size); err != nil {
		return nil, err
	}
	return pairs, nil
}

func blockPair(pairs []byte, id uint32) ([]byte, bool) {
	for len(pairs) >= 12 {
		n := binary.LittleEndian.Uint64(pairs)
		if n < 4 || n > uint64(len(pairs)-8) {
			return nil, false
		}
		pair := pairs[8 : 8+n]
		if binary.LittleEndian.Uint32(pair) == id {
			return pair[4:], true
		}
		pairs = pairs[8+n:]
	}
	return nil, false
}

// lengthPrefixed takes one uint32-length-prefixed field off b.
func lengthPrefixed(b []byte) (field, rest []byte, err error) {
	if len(b) < 4 {
		return nil, nil, errors.New("short signature block")
	}
	n := binary.LittleEndian.Uint32(b)
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, errors.New("short signature block")
	}
	return b[4 : 4+n], b[4+n:], nil
}

// firstCertificate: signers → first signer → signed data → (digests, certificates) → first.
func firstCertificate(value []byte) ([]byte, error) {
	signers, _, err := lengthPrefixed(value)
	if err != nil {
		return nil, err
	}
	signer, _, err := lengthPrefixed(signers)
	if err != nil {
		return nil, err
	}
	signed, _, err := lengthPrefixed(signer)
	if err != nil {
		return nil, err
	}
	_, rest, err := lengthPrefixed(signed) // digests
	if err != nil {
		return nil, err
	}
	certs, _, err := lengthPrefixed(rest)
	if err != nil {
		return nil, err
	}
	cert, _, err := lengthPrefixed(certs)
	if err != nil {
		return nil, err
	}
	return cert, nil
}

// installedAPK is the APK this process runs from: Android maps its base.apk.
func installedAPK() string {
	f, err := os.Open("/proc/self/maps")
	if err != nil {
		return ""
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if i := strings.Index(line, "/data/app/"); i >= 0 && strings.HasSuffix(line, "/base.apk") {
			return line[i:]
		}
	}
	return ""
}

// sameSigner says whether update is signed like the running companion. True when the
// running APK can't be read: Android still checks.
func sameSigner(update string) (bool, error) {
	running := installedAPK()
	if running == "" {
		return true, nil
	}
	have, err := apkSigner(running)
	if err != nil {
		return true, nil
	}
	want, err := apkSigner(update)
	if err != nil {
		return false, err
	}
	return bytes.Equal(have[:], want[:]), nil
}
