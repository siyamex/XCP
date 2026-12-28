package install

import (
	"slices"
	"testing"
)

func TestRHELUnits(t *testing.T) {
	got := rhelUnits([]string{"enable", "--now", "apache2.service", "php8.3-fpm.service", "redis-server.service", "xcp-api.service"})
	if !slices.Equal(got, []string{"enable", "--now", "httpd.service", "php83-php-fpm.service", "redis.service", "xcp-api.service"}) {
		t.Error(got)
	}
	if got := rhelUnits([]string{"disable", "ssh.service", "cron.service"}); !slices.Equal(got, []string{"disable", "sshd.service", "crond.service"}) {
		t.Error("B10:", got)
	}
	if got := rhelUnits([]string{"restart", "apache2.service"}); got[1] != "apache2.service" {
		t.Error("restart works on the alias:", got)
	}
}
