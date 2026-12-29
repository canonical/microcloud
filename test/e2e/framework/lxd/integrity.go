package lxd

import (
	"fmt"
	"math/rand"
	"strings"
	"time"
)

// integrityExecTimeout bounds how long each in-guest integrity command may take to complete.
const integrityExecTimeout = 1 * time.Minute

// Paths of the files SeedIntegrityData writes inside an instance.
const (
	integrityDir         = "/root/e2e-integrity"
	integrityPayloadPath = integrityDir + "/payload.bin"
	integrityMarkerPath  = integrityDir + "/marker.txt"
	integritySymlinkPath = integrityDir + "/marker.link"
)

// integrityMissing is reported for any field whose underlying file does not exist.
const integrityMissing = "missing"

// Fingerprint captures the state of the integrity data inside an instance, so it can be compared
// for equality before and after an operation such as a snapshot restore or a backup import.
type Fingerprint struct {
	// PayloadSHA256 is the sha256 checksum of a random binary payload.
	PayloadSHA256 string
	// MarkerContent is the content of a small text marker file.
	MarkerContent string
	// MarkerStat is the marker file's mode, owner UID, owner GID, and size.
	MarkerStat string
	// SymlinkTarget is the target of a symlink pointing at the marker file.
	SymlinkTarget string
}

// SeedIntegrityData writes a random binary payload, a marker file with non-default mode and
// ownership, and a symlink inside instance on conn, then returns their fingerprint.
func SeedIntegrityData(conn *Connection, instance string) (Fingerprint, error) {
	err := writeIntegrityData(conn, instance, "0640", "1000:1000", "marker.txt")
	if err != nil {
		return Fingerprint{}, fmt.Errorf("Cannot seed integrity data in instance %q: %w", instance, err)
	}

	return ReadIntegrityFingerprint(conn, instance)
}

// MutateIntegrityData overwrites the integrity data previously written by SeedIntegrityData
// inside instance on conn with different content, mode, ownership, and symlink target, then
// returns the new fingerprint.
func MutateIntegrityData(conn *Connection, instance string) (Fingerprint, error) {
	err := writeIntegrityData(conn, instance, "0600", "0:0", "payload.bin")
	if err != nil {
		return Fingerprint{}, fmt.Errorf("Cannot mutate integrity data in instance %q: %w", instance, err)
	}

	return ReadIntegrityFingerprint(conn, instance)
}

// DeleteIntegrityMarker deletes the marker file and its symlink inside instance on conn, leaving
// the payload in place.
func DeleteIntegrityMarker(conn *Connection, instance string) error {
	script := fmt.Sprintf("rm -f %s %s && sync", integrityMarkerPath, integritySymlinkPath)

	err := runIntegrityScript(conn, instance, script)
	if err != nil {
		return fmt.Errorf("Cannot delete integrity marker in instance %q: %w", instance, err)
	}

	return nil
}

// ReadIntegrityFingerprint returns the fingerprint of the integrity data inside instance on conn.
// Fields whose underlying file does not exist are reported as "missing".
func ReadIntegrityFingerprint(conn *Connection, instance string) (Fingerprint, error) {
	script := strings.Join([]string{
		fmt.Sprintf("(sha256sum %s 2>/dev/null || echo %s) | cut -d' ' -f1", integrityPayloadPath, integrityMissing),
		fmt.Sprintf("(cat %s 2>/dev/null || echo %s) | head -n1", integrityMarkerPath, integrityMissing),
		fmt.Sprintf("stat -c '%%a %%u %%g %%s' %s 2>/dev/null || echo %s", integrityMarkerPath, integrityMissing),
		fmt.Sprintf("readlink %s 2>/dev/null || echo %s", integritySymlinkPath, integrityMissing),
	}, "; ")

	stdout, stderr, rc, err := ExecInInstanceOn(conn.Server(), instance, []string{"bash", "-c", script}, nil, integrityExecTimeout)
	if err != nil {
		return Fingerprint{}, fmt.Errorf("Cannot read integrity fingerprint in instance %q: %w", instance, err)
	}

	if rc != 0 {
		return Fingerprint{}, fmt.Errorf("Cannot read integrity fingerprint in instance %q: Command exited with code %d (output: %s)", instance, rc, stdout+stderr)
	}

	lines := strings.Split(strings.TrimRight(stdout, "\n"), "\n")
	if len(lines) != 4 {
		return Fingerprint{}, fmt.Errorf("Cannot read integrity fingerprint in instance %q: Unexpected output %q", instance, stdout)
	}

	return Fingerprint{
		PayloadSHA256: lines[0],
		MarkerContent: lines[1],
		MarkerStat:    lines[2],
		SymlinkTarget: lines[3],
	}, nil
}

// writeIntegrityData (re)writes the payload, marker, and symlink inside instance on conn, applying
// mode and owner to the marker file and pointing the symlink at symlinkTarget.
func writeIntegrityData(conn *Connection, instance, mode, owner, symlinkTarget string) error {
	marker := fmt.Sprintf("marker-%06d", rand.Intn(1_000_000))

	script := strings.Join([]string{
		"set -e",
		"mkdir -p " + integrityDir,
		"head -c 4M /dev/urandom > " + integrityPayloadPath,
		fmt.Sprintf("echo %s > %s", marker, integrityMarkerPath),
		fmt.Sprintf("chmod %s %s", mode, integrityMarkerPath),
		fmt.Sprintf("chown %s %s", owner, integrityMarkerPath),
		fmt.Sprintf("ln -sfn %s %s", symlinkTarget, integritySymlinkPath),
		"sync",
	}, "; ")

	return runIntegrityScript(conn, instance, script)
}

// runIntegrityScript runs script with bash inside instance on conn, returning an error if it
// cannot be run or exits non-zero.
func runIntegrityScript(conn *Connection, instance, script string) error {
	stdout, stderr, rc, err := ExecInInstanceOn(conn.Server(), instance, []string{"bash", "-c", script}, nil, integrityExecTimeout)
	if err != nil {
		return err
	}

	if rc != 0 {
		return fmt.Errorf("Command exited with code %d (output: %s)", rc, stdout+stderr)
	}

	return nil
}
