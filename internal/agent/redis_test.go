package agent

import (
	"strings"
	"testing"
)

func TestRenderRedis(t *testing.T) {
	c := RenderRedisConf("/home/alice", 64)
	for _, want := range []string{
		"port 0\n", "unixsocket /home/alice/.redis/redis.sock\n", "unixsocketperm 700\n", "maxmemory 64mb\n",
		"maxmemory-policy allkeys-lru\n", "save \"\"\n", "appendonly no\n", "rename-command CONFIG \"\"\n",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("conf lacks %q", want)
		}
	}
	u := RenderRedisUnit("alice", "/home/alice", "/etc/xcp/redis/alice.conf")
	for _, want := range []string{
		"User=alice\n", "Slice=xcp-u-alice.slice\n", "ExecStart=/usr/bin/redis-server /etc/xcp/redis/alice.conf\n",
		"ExecStartPre=/usr/bin/mkdir -p -m 0700 /home/alice/.redis\n", "Type=notify\n", "NoNewPrivileges=yes\n",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	if RedisSocket("/home", "alice") != "/home/alice/.redis/redis.sock" || RedisUnit("alice") != "xcp-redis-alice.service" {
		t.Error("names")
	}
}

func TestRenderMemcached(t *testing.T) {
	u := RenderMemcachedUnit("alice", "/home/alice", 64)
	for _, want := range []string{
		"User=alice\n", "Slice=xcp-u-alice.slice\n", "ExecStartPre=/usr/bin/mkdir -p -m 0700 /home/alice/.memcached\n",
		"ExecStart=/usr/bin/memcached -s /home/alice/.memcached/memcached.sock -a 0700 -m 64 -c 512 -t 2\n",
		"MemoryMax=96M\n", "NoNewPrivileges=yes\n",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("unit lacks %q", want)
		}
	}
	if _, start, _ := strings.Cut(u, "ExecStart="); strings.Contains(start, " -l ") || strings.Contains(start, " -p ") {
		t.Error("listens on TCP")
	}
	if MemcachedSocket("/home", "alice") != "/home/alice/.memcached/memcached.sock" || MemcachedUnit("alice") != "xcp-memcached-alice.service" {
		t.Error("names")
	}
}
