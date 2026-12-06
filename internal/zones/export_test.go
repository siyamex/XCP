package zones

import "time"

// SetDDNSInterval changes the time between two changes of a dynamic host's
// addresses, for the tests.
func SetDDNSInterval(d time.Duration) { ddnsMinInterval = d }
