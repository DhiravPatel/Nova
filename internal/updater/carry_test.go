package updater_test

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules"
	"github.com/nova-desktop/nova/internal/updater"
)

// book is a file with the real form of NOVA's records.
func book(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	k := coretest.NewIn(t, dir, modules.Register)
	path := k.Records.Path()
	if err := k.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := core.OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range strings.Split(script, ";\n") {
		if q = strings.TrimSpace(q); q != "" {
			if _, err := s.Exec(t.Context(), q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	return path
}

const day = "2026-06-01T00:00:00.000Z"

func person(id, state string) string {
	return fmt.Sprintf("INSERT INTO iam_identity (id,login,name,state,handle,created_at) VALUES ('%[1]s','%[1]s','%[1]s','active',x'%s','%s');\n", id, hex.EncodeToString([]byte(fmt.Sprintf("%-32s", id))), day) +
		map[string]string{"suspended": "UPDATE iam_identity SET state='suspended' WHERE id='" + id + "';\n",
			"removed": "UPDATE iam_identity SET state='suspended' WHERE id='" + id + "';\nUPDATE iam_identity SET state='removed' WHERE id='" + id + "';\n"}[state]
}

func right(id, who, role, ended string) string {
	return fmt.Sprintf("INSERT INTO iam_right (id,person,role,scope,since,giver,ended_at) VALUES ('%s','%s','%s','everything','%s','x','%s');\n", id, who, role, day, ended)
}

func session(id, who string) string {
	return fmt.Sprintf("INSERT INTO iam_session (id,token,person,state,method,device,ip,mode,stay,created_at,seen_at,confirmed_until) VALUES ('%s',x'%s','%s','active','passkey','b','::1','tunnel',0,'%s','%s','2099');\n", id, hex.EncodeToString([]byte(id)), who, day, day)
}

func token(id, who string) string {
	id = (id + strings.Repeat("0", 24))[:24]
	return fmt.Sprintf("INSERT INTO iam_token (id,person,name,hash,rights,networks,parent,days,created_at,until) VALUES ('%s','%s','%s','h','[]','[]','',30,'%s','2099-01-01T00:00:00.000Z');\n", id, who, id, day)
}

func profile(id, state string) string {
	return fmt.Sprintf("INSERT INTO ins_profile (id,state,data,at) VALUES ('%s','%s','{}','%s');\n", id, state, day)
}

func password(who, hash string) string {
	return fmt.Sprintf("INSERT INTO iam_password (person,hash,changed_at) VALUES ('%s','%s','%s');\n", who, hash, day)
}

func passkey(id, who string) string {
	return fmt.Sprintf("INSERT INTO iam_passkey (id,person,name,credential_id,host,credential,sign_count,created_at) VALUES ('%[1]s','%[2]s','k',x'%[3]s','h','{}',1,'%[4]s');\n", id, who, hex.EncodeToString([]byte(id)), day)
}

func invitation(id, state, secret string) string {
	return fmt.Sprintf("INSERT INTO prm_invitation (id,token,state,name,email,role,scope,except_for,access_until,how,account,created_at,until,by_id,by_name) VALUES ('%s',%s,'%s','n','','Viewer','everything','[]','','none','','%s','2099','ann','ann');\n", id, secret, state, day)
}

func all(t *testing.T, path, query string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, " ")
}

func TestUPD07_CarryOver(t *testing.T) {
	then := book(t, person("ann", "")+person("bob", "")+person("cleo", "")+person("dan", "")+
		right("r1", "ann", "Owner", "")+right("r2", "bob", "Administrator", "")+right("r3", "cleo", "Administrator", "")+right("r4", "dan", "Viewer", "")+
		session("s1", "cleo")+session("s2", "cleo")+session("s3", "bob")+
		token("t1", "cleo")+token("t2", "cleo")+token("t3", "cleo")+token("t4", "bob")+
		password("cleo", "old")+password("dan", "dan")+passkey("lost", "cleo")+passkey("kept", "cleo")+
		invitation("i1", "open", "x'01'")+invitation("i2", "open", "x'02'")+profile("p1", "kept")+profile("p2", "active"))
	now := book(t, person("ann", "")+person("bob", "")+person("cleo", "")+person("dan", "")+person("eve", "")+
		right("r5", "eve", "Owner", "")+right("r1", "ann", "Owner", day)+right("r2", "bob", "Administrator", "")+right("r3", "cleo", "Administrator", day)+right("r6", "cleo", "Viewer", "")+right("r4", "dan", "Viewer", "")+
		session("s1", "cleo")+
		token("t1", "cleo")+token("t3", "cleo")+"UPDATE iam_token SET state='paused', paused_why='emergency' WHERE id LIKE 't3%';\n"+
		password("cleo", "new")+password("eve", "eve")+password("dan", "dan")+"UPDATE iam_password SET blocked=1 WHERE person='dan';\n"+passkey("kept", "cleo")+
		invitation("i1", "open", "x'01'")+invitation("i2", "withdrawn", "NULL")+profile("p1", "closed")+profile("p2", "active")+
		"UPDATE iam_identity SET state='suspended' WHERE id IN ('ann','bob');\nUPDATE iam_identity SET state='removed' WHERE id='ann';\n")
	if err := updater.CarryOver(t.Context(), then, now, false); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]string{
		`SELECT id||':'||state FROM iam_identity ORDER BY id`:                       "ann:removed bob:suspended cleo:active dan:active eve:active",
		`SELECT id FROM iam_owner`:                                                  "eve",
		`SELECT person||':'||role FROM iam_right WHERE ended_at='' ORDER BY person`: "bob:Administrator dan:Viewer eve:Owner",
		`SELECT id FROM iam_session WHERE state<>'ended'`:                           "s1",
		`SELECT count(*) FROM iam_session WHERE confirmed_until<>''`:                "0",
		`SELECT substr(id,1,2)||':'||state FROM iam_token ORDER BY id`:              "t1:active t2:ended t3:paused t4:ended",
		`SELECT person||':'||hash||':'||blocked FROM iam_password ORDER BY person`:  "cleo:new:0 dan:dan:1 eve:eve:0",
		`SELECT id FROM iam_passkey`:                                                "kept",
		`SELECT id||':'||state FROM prm_invitation ORDER BY id`:                     "i1:open i2:withdrawn",
		`SELECT id||':'||state FROM ins_profile ORDER BY id`:                        "p1:closed p2:active",
	} {
		if got := all(t, then, q); got != want {
			t.Errorf("%s: %q, expected %q", q, got, want)
		}
	}
	// A version with an attacked hole starts without any open address.
	if err := updater.CarryOver(t.Context(), then, "", true); err != nil {
		t.Fatal(err)
	}
	if got := all(t, then, `SELECT count(*) FROM ins_profile WHERE state<>'closed' OR ended_at=''`); got != "0" {
		t.Error(got, all(t, then, `SELECT id||':'||state||ended_at FROM ins_profile`))
	}
}

func TestUPD07_CarryOverOlderForm(t *testing.T) {
	now := book(t, person("ann", "")+right("r1", "ann", "Owner", "")+password("ann", "x")+"UPDATE iam_password SET blocked=1;\n"+profile("p", "active"))
	// A first version had no tokens, no addresses and no blocked passwords.
	then := book(t, person("ann", "")+right("r1", "ann", "Owner", "")+password("ann", "old")+
		"ALTER TABLE iam_password DROP COLUMN blocked;\nDROP TABLE iam_token_network;\nDROP TRIGGER iam_identity_ends_tokens;\nDROP TABLE iam_token;\nDROP TABLE ins_profile;\nDROP TABLE dom_token;\n")
	if err := updater.CarryOver(t.Context(), then, now, true); err != nil {
		t.Fatal(err)
	}
	if got := all(t, then, `SELECT count(*) FROM iam_password`); got != "0" {
		t.Error("a blocked password counts again")
	}
	// Nothing is made up where records are missing, and nothing is half done.
	if err := updater.CarryOver(t.Context(), then+".none", now, true); err == nil {
		t.Error("made new records")
	}
	if err := updater.CarryOver(t.Context(), then, now+".none", true); err == nil {
		t.Error("compared with nothing")
	}
}
