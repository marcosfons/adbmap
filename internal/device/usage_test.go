package device

import "testing"

const netstats = `Active interfaces:
  mAppUidStatsMap: OK
UID stats:
  Pending bytes: 100
  History since boot:
  ident=[{type=0, ratType=13, metered=true, defaultNetwork=true, subId=1, transports={0}}] uid=10214 set=FOREGROUND tag=0x0
    NetworkStatsHistory: bucketDuration=7200
      st=1797062400 rb=1000 rp=4 tb=200 tp=4 op=0
      st=1797069600 rb=500 rp=2 tb=100 tp=2 op=0
  ident=[{type=1, ratType=-1, metered=false, defaultNetwork=true, transports={1}}] uid=10214 set=DEFAULT tag=0x0
    NetworkStatsHistory: bucketDuration=7200
      st=1797062400 rb=3000 rp=4 tb=300 tp=4 op=0
  ident=[{type=1, ratType=-1, metered=false, defaultNetwork=true, transports={1}}] uid=102140 set=DEFAULT tag=0x0
    NetworkStatsHistory: bucketDuration=7200
      st=1797062400 rb=999999 rp=4 tb=999999 tp=4 op=0
UID tag stats:
  ident=[{type=1, ratType=-1, metered=false, defaultNetwork=true, transports={1}}] uid=10214 set=DEFAULT tag=0xff
    NetworkStatsHistory: bucketDuration=7200
      st=1797062400 rb=777 rp=4 tb=777 tp=4 op=0
BPF map:
  mAppUidStatsMap:
    uid rxBytes rxPackets txBytes txPackets
    1021 394169 935 61978 857
    10214 4600 10 650 9
  mStatsMapA:
`

func TestParseUsage(t *testing.T) {
	u := ParseUsage(netstats, 10214)
	if u.RX != 4600 || u.TX != 650 {
		t.Errorf("totals %d/%d", u.RX, u.TX)
	}
	if v := u.Split["mobile fg"]; v != [2]int64{1500, 300} {
		t.Errorf("mobile fg %v", v)
	}
	if v := u.Split["wifi bg"]; v != [2]int64{3000, 300} {
		t.Errorf("wifi bg %v (another uid or a tagged row leaked in)", v)
	}
	if n := ParseUsage(netstats, 99999); n.RX != 0 || len(n.Split) != 0 {
		t.Errorf("unknown uid read %+v", n)
	}
}
