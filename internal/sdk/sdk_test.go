package sdk

import "testing"

func TestParseColumnsAndPipes(t *testing.T) {
	columns := `Installed packages:
  Path                    Version    Description
  -------                 -------    -------
  build-tools/36.0.0      36.0.0     Android SDK Build-Tools 36
  emulator                37.2.12    ->        37.3.10   Android Emulator
Available packages:
  build-tools/29.0.0      29.0.0     Android SDK Build-Tools 29
`
	inst, ups := Parse(columns)
	if len(inst) != 2 || inst[0].ID != "build-tools;36.0.0" || inst[1].Available != "37.3.10" {
		t.Fatalf("installed %+v", inst)
	}
	if len(ups) != 1 || ups[0].ID != "emulator" {
		t.Fatalf("updates %+v", ups)
	}
	pipes := `Installed packages:
  Path               | Version | Description                | Location
  -------            | ------- | -------                    | -------
  platform-tools     | 35.0.0  | Android SDK Platform-Tools | platform-tools
Available Updates:
  ID                 | Installed | Available
  -------            | -------   | -------
  platform-tools     | 35.0.0    | 37.0.3
`
	inst, ups = Parse(pipes)
	if len(inst) != 1 || len(ups) != 1 || ups[0].Available != "37.0.3" {
		t.Fatalf("pipes %+v %+v", inst, ups)
	}
}
