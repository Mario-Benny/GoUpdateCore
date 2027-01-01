//go:build ignore

// Run on the build host via build.ps1 or build.sh.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const prefix = "GoUpdateCore-v1.2.1-"

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func read(p string) []byte { b, e := os.ReadFile(p); check(e); return b }
func save(p string, b []byte, mode os.FileMode) {
	tmp, e := os.CreateTemp(filepath.Dir(p), ".build-*")
	check(e)
	_, e = tmp.Write(b)
	if e == nil {
		e = tmp.Chmod(mode)
	}
	if ce := tmp.Close(); e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(tmp.Name(), p)
	}
	if e != nil {
		os.Remove(tmp.Name())
		check(e)
	}
}
func pack(win bool, binary, license, sysLicense []byte) []byte {
	var buf bytes.Buffer
	if win {
		z := zip.NewWriter(&buf)
		for i, name := range []string{"GoUpdateCore.exe", "LICENSE", "x-sys-LICENSE.txt"} {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate}
			h.SetModTime(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
			w, e := z.CreateHeader(h)
			check(e)
			_, e = w.Write([][]byte{binary, license, sysLicense}[i])
			check(e)
		}
		check(z.Close())
	} else {
		g := gzip.NewWriter(&buf)
		t := tar.NewWriter(g)
		for i, name := range []string{"GoUpdateCore", "LICENSE", "x-sys-LICENSE.txt"} {
			data := [][]byte{binary, license, sysLicense}[i]
			check(t.WriteHeader(&tar.Header{Name: name, Mode: []int64{0755, 0644, 0644}[i], Size: int64(len(data)), Typeflag: tar.TypeReg}))
			_, e := t.Write(data)
			check(e)
		}
		check(t.Close())
		check(g.Close())
	}
	return buf.Bytes()
}
func main() {
	target := flag.String("os", "all", "windows/linux/darwin/all")
	arch := flag.String("arch", "all", "amd64/arm64/all")
	out := flag.String("out", "dist", "output root")
	flag.Parse()
	if flag.NArg() != 0 || (*target == "all") != (*arch == "all") {
		check(fmt.Errorf("specify both os and arch or neither"))
	}
	if !bytes.Contains(read("main.go"), []byte("const version = \"1.2.1\"")) {
		check(fmt.Errorf("version mismatch"))
	}
	license := read("LICENSE")
	if !bytes.Contains(bytes.ToLower(license), []byte("zlib license")) {
		check(fmt.Errorf("unexpected license"))
	}
	const marker = "\n~~~text\n"
	_, textLicense, ok := strings.Cut(strings.ReplaceAll(string(read("docs/DEPENDENCIES.md")), "\r\n", "\n"), marker)
	sysLicense, _, closed := strings.Cut(textLicense, "\n~~~")
	if !ok || !closed || sysLicense == "" {
		check(fmt.Errorf("x/sys license notice missing"))
	}
	bin, rel := filepath.Join(*out, "binaries"), filepath.Join(*out, "release")
	check(os.MkdirAll(bin, 0755))
	check(os.MkdirAll(rel, 0755))
	var raw, packages []string
	matched := false
	for _, sys := range []string{"windows", "linux", "darwin"} {
		for _, cpu := range []string{"amd64", "arm64"} {
			win := sys == "windows"
			base := prefix + sys + "-" + cpu
			name, archive := base, base+".tar.gz"
			if win {
				name += ".exe"
				archive = base + ".zip"
			}
			path := filepath.Join(bin, name)
			dest := filepath.Join(rel, archive)
			if *target == "all" || (*target == sys && *arch == cpu) {
				matched = true
				fmt.Println("Building", name)
				cmd := exec.Command("go", "build", "-buildvcs=false", "-trimpath", "-ldflags=-s -w", "-o", path, ".")
				cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+sys, "GOARCH="+cpu, "GOFLAGS=", "GOWORK=off")
				cmd.Stdout = os.Stdout
				cmd.Stderr = os.Stderr
				check(cmd.Run())
				info, e := buildinfo.ReadFile(path)
				check(e)
				settings := map[string]string{}
				for _, kv := range info.Settings {
					settings[kv.Key] = kv.Value
				}
				if settings["GOOS"] != sys || settings["GOARCH"] != cpu || settings["CGO_ENABLED"] != "0" || settings["-trimpath"] != "true" {
					check(fmt.Errorf("metadata mismatch: %v", settings))
				}
				save(dest, pack(win, read(path), license, []byte(sysLicense+"\n")), 0644)
			}
			if _, e := os.Stat(path); e == nil {
				raw = append(raw, fmt.Sprintf("%x  %s\n", sha256.Sum256(read(path)), name))
			}
			if _, e := os.Stat(dest); e == nil {
				line := fmt.Sprintf("%x  %s\n", sha256.Sum256(read(dest)), archive)
				packages = append(packages, line)
				save(dest+".sha256", []byte(line), 0644)
			}
		}
	}
	if !matched {
		check(fmt.Errorf("unsupported target"))
	}
	sort.Strings(raw)
	sort.Strings(packages)
	save(filepath.Join(bin, "SHA256SUMS.txt"), []byte(strings.Join(raw, "")), 0644)
	save(filepath.Join(rel, "SHA256SUMS.txt"), []byte(strings.Join(packages, "")), 0644)
}
