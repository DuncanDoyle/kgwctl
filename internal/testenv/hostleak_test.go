package testenv

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// homeLAN matches 192.168.0.0/16, the usual home and office network range.
var homeLAN = regexp.MustCompile(`\b192\.168\.\d{1,3}\.\d{1,3}\b`)

// TestTestdataHasNoHostDetails: no checked-in bundle archive carries a
// home-network address, or the address, name or home directory of the machine running the test.
func TestTestdataHasNoHostDetails(t *testing.T) {
	needles := hostNeedles(t)
	root := filepath.Join("..", "..")
	archives := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == ".agents-tmp") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".tar.gz") || !strings.Contains(path, "testdata") {
			return nil
		}
		archives++
		for member, data := range archiveMembers(t, path) {
			// Messages never echo the value: CI logs are public.
			if homeLAN.Match(data) {
				t.Errorf("%s: %s holds a 192.168.0.0/16 address; use 192.0.2.x (RFC 5737)", path, member)
			}
			for _, n := range needles {
				if bytes.Contains(data, []byte(n)) {
					t.Errorf("%s: %s holds this machine's network address, hostname or home directory", path, member)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if archives == 0 {
		t.Fatal("found no testdata archives; the walk root is wrong")
	}
}

// hostNeedles returns this machine's non-loopback IPv4 addresses, hostname
// and home directory (each when specific enough to search for).
func hostNeedles(t *testing.T) []string {
	t.Helper()
	var out []string
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	if h, err := os.Hostname(); err == nil && len(h) >= 6 && h != "localhost" {
		out = append(out, h)
	}
	if h, err := os.UserHomeDir(); err == nil && len(h) >= 6 {
		out = append(out, h)
	}
	return out
}

// archiveMembers reads every regular file of a gzipped tar archive.
func archiveMembers(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	out := map[string][]byte{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out[h.Name] = data
	}
}
