package main

import "testing"

func TestResourceFilenamePolicy(t *testing.T) {
	strict := corePolicy{StrictType: true, Extensions: defaultExtensions}
	for _, name := range []string{"ClassTool-v1.2.2-Setup.EXE", "update.tar.gz", "汉字.ZIP", "bundle.msixbundle"} {
		if err := validResourceName(name, strict); err != nil {
			t.Errorf("rejected %q: %v", name, err)
		}
	}
	for _, name := range []string{"../escape.exe", `C:\absolute.exe`, `folder\file.zip`, "CON.zip", "LPT1.EXE", "COM¹.zip", "bad.zip ", "bad.zip.", "file.txt"} {
		if err := validResourceName(name, strict); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	open := corePolicy{StrictType: false}
	if err := validResourceName("anything.unknown", open); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../escape.unknown", "CON.unknown"} {
		if err := validResourceName(name, open); err == nil {
			t.Errorf("unsafe filename accepted with strict mode off: %q", name)
		}
	}
	custom := corePolicy{StrictType: true, Extensions: []string{".foo"}}
	if err := validResourceName("RESOURCE.FOO", custom); err != nil {
		t.Fatal(err)
	}
	if err := validResourceName("RESOURCE.zip", custom); err == nil {
		t.Fatal("custom extension policy ignored")
	}
}
