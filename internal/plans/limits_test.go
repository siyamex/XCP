package plans

import "testing"

func TestPHPWorkers(t *testing.T) {
	procs, own := int64(40), int64(30)
	l := Limits{Processes: &procs}
	if l.PHPWorkers() != 10 || l.PHPWorkers(0) != 10 || l.PHPWorkers(25) != 25 {
		t.Errorf("derived %d, server default %d", l.PHPWorkers(), l.PHPWorkers(25))
	}
	l.PHPWorkersN = &own
	if l.PHPWorkers(25) != 30 {
		t.Errorf("the package's own: %d", l.PHPWorkers(25))
	}
	bad := int64(0)
	l.PHPWorkersN = &bad
	if err := l.Normalize(); err == nil {
		t.Error("0 PHP workers accepted")
	}
}
