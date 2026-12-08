package main

import "testing"

func TestShellIn(t *testing.T) {
	passwd := "root:x:0:0:root:/root:/bin/bash\n" +
		"jail1:x:10001:10001::/home/jail1:/usr/sbin/xcp-jailsh\n" +
		"full1:x:10002:10002::/home/full1:/bin/bash\n" +
		"none1:x:10003:10003::/home/none1:/usr/sbin/nologin\n" +
		"broken\n" +
		"\n"
	for uid, want := range map[int]string{
		10001: "/usr/sbin/xcp-jailsh", // a jailed account's jobs run in its jail
		10002: "/bin/sh",
		10003: "/bin/sh",
		0:     "/bin/sh",
		99999: "/bin/sh", // not there: plain
		1000:  "/bin/sh",
	} {
		if got := shellIn(passwd, uid); got != want {
			t.Errorf("uid %d: %s, want %s", uid, got, want)
		}
	}
	// 1000 must not match 10001 or any prefix of a uid.
	if got := shellIn("x:x:100010:1::/h:/usr/sbin/xcp-jailsh\n", 10001); got != "/bin/sh" {
		t.Errorf("a uid that only starts the same: %s", got)
	}
}
