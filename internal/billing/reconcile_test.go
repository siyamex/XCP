package billing

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/siyamex/XCP/internal/auth"
)

func TestBulkInvoices(t *testing.T) {
	r := newRig(t)
	r.configure()
	var mb mailbox
	mb.use(r)
	acc, _ := r.monthlyCustomer("tom")
	ctx, c := context.Background(), auth.Client{}
	var ids []string
	for i := range 3 {
		inv, err := r.s.CreateInvoice(ctx, c, r.admin, ManualInvoiceInput{AccountID: acc, Currency: "usd", Lines: []Line{{Description: fmt.Sprint("Work ", i), AmountMinor: 1000}}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, inv.ID)
	}
	if _, err := r.s.Bulk(ctx, c, r.admin, BulkInput{IDs: ids, Action: "delete"}); err == nil {
		t.Fatal("an unknown action")
	}
	res, err := r.s.Bulk(ctx, c, r.admin, BulkInput{IDs: append(ids, "nope", ids[0]), Action: "remind"})
	if err != nil || len(res) != 4 || !res[0].OK || res[3].OK || res[3].Error != "not found" {
		t.Fatalf("remind: %+v %v", res, err)
	}
	if got := strings.Count(mb.subjects(), "Invoice reminder"); got != 3 {
		t.Fatalf("reminders: %d", got)
	}
	if res, err = r.s.Bulk(ctx, c, r.admin, BulkInput{IDs: ids[:2], Action: "mark_paid", Method: "cash"}); err != nil || !res[0].OK || !res[1].OK {
		t.Fatalf("paid: %+v %v", res, err)
	}
	if res, err = r.s.Bulk(ctx, c, r.admin, BulkInput{IDs: ids, Action: "cancel"}); err != nil || res[0].OK || !res[2].OK {
		t.Fatalf("cancel: %+v %v", res, err)
	}
	if st, _ := r.status(ids[2]); st != Cancelled {
		t.Fatalf("cancelled: %s", st)
	}
}

func TestReconcile(t *testing.T) {
	r := newRig(t)
	r.configure()
	ctx := context.Background()
	paid := r.order("PBIG", "paid")
	if err := r.hook(completed("evt_p", paid.ID, "cs_1", 500, "usd")); err != nil {
		t.Fatal(err)
	}
	r.waitStatus(paid.ID, Active)
	open := r.order("PBIG", "open") // paid at Stripe, the webhook lost
	r.sessions = fmt.Sprintf(`{"data":[
		{"id":"cs_1","client_reference_id":%q,"payment_status":"paid","amount_total":500,"currency":"usd","metadata":{"order_id":%q}},
		{"id":"cs_2","client_reference_id":%q,"payment_status":"paid","amount_total":500,"currency":"usd","metadata":{"order_id":%q}},
		{"id":"cs_9","client_reference_id":"ghost","payment_status":"paid","amount_total":100,"currency":"usd","metadata":{}},
		{"id":"cs_8","client_reference_id":"x","payment_status":"unpaid","amount_total":100,"currency":"usd","metadata":{}}
	],"has_more":false}`, paid.ID, paid.ID, open.ID, open.ID)
	// A payment record that does not add up.
	if _, err := r.db.W.Exec(`INSERT INTO payments (id, order_id, seller_id, kind, method, amount_minor, currency, reference, note, created_by, created_at) VALUES ('PX', ?, '', 'payment', 'bank', 50, 'usd', '', '', '', ?)`, paid.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rec, err := r.s.Reconcile(ctx, r.admin, now.AddDate(0, 0, -1), now.AddDate(0, 0, 1))
	if err != nil || !rec.Stripe || rec.Checked != 3 || rec.Error != "" {
		t.Fatalf("reconcile: %+v %v", rec, err)
	}
	var details []string
	for _, m := range rec.Issues {
		details = append(details, m.OrderID+": "+m.Detail)
	}
	all := strings.Join(details, "\n")
	if len(rec.Issues) != 3 || !strings.Contains(all, open.ID+": paid at Stripe, still open here") || !strings.Contains(all, "ghost: paid at Stripe, but no such invoice") || !strings.Contains(all, paid.ID+": payments recorded 5.50 USD") {
		t.Fatalf("issues:\n%s", all)
	}
	if _, err := r.s.Reconcile(ctx, r.admin, now, now.AddDate(-2, 0, 0)); err == nil {
		t.Fatal("a period backwards")
	}
}
