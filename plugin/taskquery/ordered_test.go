package taskquery

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

type orderFixture struct {
	path                      string
	db                        *bolt.DB
	name                      string
	scanned, visited, decoded int
}

func fixtureRow(domain string, i int) Summary {
	// Equal instants, sub-second resolution, missing times, and pre-epoch rows.
	stamp := time.Unix(int64(i/12)-6, int64((i/4)%3)).In(time.FixedZone("fixture", 8*3600))
	row := Summary{ID: fmt.Sprintf("%04d", i), Ref: fmt.Sprintf("%s:%04d", domain, i), Domain: domain, Kind: "manual_test", Source: "manual", Status: "completed", Object: Object{ID: []string{"abc", "a", "abc\x00x", "测试", "", "A"}[i%6], Label: "Synthetic entry"}, CreatedAt: &stamp, Active: i%5 == 0, NeedsAttention: i%7 == 0}
	if i%31 == 0 {
		row.CreatedAt = nil
	}
	if i%17 == 0 {
		row.Source = "scheduled"
	}
	return row
}

func (f *orderFixture) open(t *testing.T) {
	t.Helper()
	db, err := bolt.Open(f.path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.db = db
}
func (f *orderFixture) update(t *testing.T, fn func(*bolt.Tx) error) {
	t.Helper()
	if err := f.db.Update(fn); err != nil {
		t.Fatal(err)
	}
}

func fixtureStore(tx *bolt.Tx, row Summary, project bool) error {
	raw, err := json.Marshal(row)
	if err != nil {
		return err
	}
	if err := tx.Bucket([]byte("rows")).Put([]byte(row.ID), raw); err != nil {
		return err
	}
	if project {
		return PutIndex(tx, "rows", row.ID, &row)
	}
	return nil
}

func rebuildFixture(tx *bolt.Tx) error {
	return RebuildIndex(tx, []string{"rows", "absent"}, func(name, key string, raw []byte) (*Summary, error) {
		var row Summary
		if err := json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		return &row, nil
	})
}

func newOrderFixture(t *testing.T, name string, n int) *orderFixture {
	t.Helper()
	f := &orderFixture{name: name, path: filepath.Join(t.TempDir(), "fixture.db")}
	f.open(t)
	t.Cleanup(func() { _ = f.db.Close() })
	f.update(t, func(tx *bolt.Tx) error {
		if _, err := tx.CreateBucket([]byte("rows")); err != nil {
			return err
		}
		for i := range n {
			if err := fixtureStore(tx, fixtureRow(name, i), false); err != nil {
				return err
			}
		}
		return rebuildFixture(tx)
	})
	return f
}

func (f *orderFixture) provider(fast bool) Provider {
	p := Provider{Name: f.name, Scan: func(emit func(Summary) error) error {
		if fast {
			f.scanned++
		}
		return f.db.View(func(tx *bolt.Tx) error { return ScanIndex(tx, emit) })
	}}
	if fast {
		p.Ordered = &OrderedIndex{View: f.db.View, Observe: func(v, d int) { f.visited += v; f.decoded += d }}
	}
	return p
}

func comparePages(t *testing.T, query url.Values, sources ...*orderFixture) Page {
	t.Helper()
	now := time.Unix(1800000000, 0)
	var fast, legacy []Provider
	for _, f := range sources {
		fast = append(fast, f.provider(true))
		legacy = append(legacy, f.provider(false))
	}
	before, err := Query(query, legacy, now)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := Query(query, fast, now)
	if err != nil || !reflect.DeepEqual(before, actual) {
		t.Fatalf("query %v: different pages (%+v vs %+v), err=%v", query, before.Counts, actual.Counts, err)
	}
	return actual
}

func TestOrderedIndexShadowPagingAndFilters(t *testing.T) {
	q := newOrderFixture(t, "quality", 351)
	a := newOrderFixture(t, "accounts", 209)
	for _, filter := range []url.Values{
		{}, {"domain": {"accounts"}}, {"state": {"active"}}, {"state": {"finished"}}, {"state": {"attention"}}, {"object": {"abc"}}, {"object": {"a"}}, {"object": {"abc\x00x"}}, {"object": {"测试"}, "state": {"active"}}, {"object": {"A"}, "domain": {"quality"}},
	} {
		filter.Set("limit", "17")
		seen := map[string]bool{}
		for {
			q.decoded, a.decoded = 0, 0
			page := comparePages(t, filter, q, a)
			if q.decoded > 18 || a.decoded > 18 || page.Partial {
				t.Fatal("unbounded or incomplete read")
			}
			for _, row := range page.Items {
				if seen[row.Ref] {
					t.Fatal("repeated task")
				}
				seen[row.Ref] = true
			}
			if !page.HasMore {
				if len(seen) != page.Counts.Total {
					t.Fatal("missing task")
				}
				break
			}
			if page.NextCursor == "" {
				t.Fatal("missing continuation")
			}
			filter.Set("cursor", page.NextCursor)
		}
	}
	if a.scanned+q.scanned != 0 {
		t.Fatal("common filter unexpectedly scanned projections")
	}
	q.visited, q.decoded = 0, 0
	page := comparePages(t, url.Values{"limit": {"30"}, "object": {"abc"}}, q)
	if page.Counts.Total != 59 || q.visited != 59 || q.decoded != 31 {
		t.Fatalf("read %d, decoded %d", q.visited, q.decoded)
	}
	if _, err := Query(url.Values{"object": {"a"}, "cursor": {page.NextCursor}}, []Provider{q.provider(true)}, time.Now()); err == nil {
		t.Fatal("filter cursor was reused")
	}
	for _, complex := range []url.Values{{"q": {"synthetic ENTRY"}}, {"kind": {"manual_test"}}, {"source": {"manual"}}, {"object": {"missing"}}} {
		comparePages(t, complex, q)
	}
	if q.scanned != 4 {
		t.Fatal("fallback was not exercised")
	}
}

func TestOrderedIndexTransactionsRetentionReopenAndRollback(t *testing.T) {
	f := newOrderFixture(t, "quality", 51)
	page := comparePages(t, url.Values{"limit": {"7"}}, f)
	prior := fixtureRow(f.name, 6)
	changed := prior
	changed.Object.ID = "moved"
	changed.Active = true
	changed.NeedsAttention = true
	ts := time.Date(2056, 1, 1, 1, 2, 3, 4, time.UTC)
	changed.CreatedAt = &ts
	rollback := errors.New("intentional rollback")
	err := f.db.Update(func(tx *bolt.Tx) error {
		if err := fixtureStore(tx, changed, true); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if after := comparePages(t, url.Values{"limit": {"7"}}, f); !reflect.DeepEqual(page, after) {
		t.Fatal("uncommitted index observed")
	}
	f.update(t, func(tx *bolt.Tx) error {
		if err := fixtureStore(tx, changed, true); err != nil {
			return err
		}
		changed.Active = false
		if err := fixtureStore(tx, changed, true); err != nil {
			return err
		}
		if err := fixtureStore(tx, changed, true); err != nil {
			return err
		}
		later := fixtureRow(f.name, 777)
		return fixtureStore(tx, later, true)
	})
	comparePages(t, url.Values{"cursor": {page.NextCursor}, "limit": {"7"}}, f)
	if moved := comparePages(t, url.Values{"object": {"moved"}}, f); moved.Counts != (Counts{Total: 1, Attention: 1}) {
		t.Fatal(moved.Counts)
	}
	if f.scanned != 0 {
		t.Fatal("successful update disabled the ordered path")
	}
	f.update(t, func(tx *bolt.Tx) error {
		// Retention may remove the original row before a projection rebuild.
		return tx.Bucket([]byte("rows")).Delete([]byte(prior.ID))
	})
	if got := comparePages(t, url.Values{"object": {"moved"}}, f); got.Counts.Total != 0 || f.scanned != 0 {
		t.Fatal("deleted authority was returned")
	}
	f.update(t, func(tx *bolt.Tx) error {
		if err := PutIndex(tx, "rows", changed.ID, nil); err != nil {
			return err
		}
		return PutIndex(tx, "rows", changed.ID, nil)
	})
	if got := comparePages(t, nil, f); got.Counts.Total != 51 || f.scanned != 0 {
		t.Fatal("unexpected after delete")
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.open(t)
	if got := comparePages(t, nil, f); got.Counts.Total != 51 || f.scanned != 0 {
		t.Fatal("reopen lost order")
	}
	err = f.db.Update(func(tx *bolt.Tx) error {
		return RebuildIndex(tx, []string{"rows"}, func(string, string, []byte) (*Summary, error) { return nil, rollback })
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if got := comparePages(t, nil, f); got.Counts.Total != 51 || f.scanned != 0 {
		t.Fatal("partial rebuild escaped")
	}
	// An older binary can read and update the original index without the derived tree.
	f.update(t, func(tx *bolt.Tx) error {
		if err := tx.DeleteBucket([]byte(orderBucket)); err != nil {
			return err
		}
		return fixtureStore(tx, fixtureRow(f.name, 999), true)
	})
	if got := comparePages(t, nil, f); got.Counts.Total != 52 || f.scanned != 1 {
		t.Fatal("old path lost write")
	}
	f.update(t, rebuildFixture)
	if got := comparePages(t, nil, f); got.Counts.Total != 52 || f.scanned != 1 {
		t.Fatal("rebuild lost write")
	}
}

func TestOrderedIndexDamageIsOptionalAndDomainFailuresAreAtomic(t *testing.T) {
	q := newOrderFixture(t, "quality", 50)
	a := newOrderFixture(t, "accounts", 40)
	row := fixtureRow("quality", 6)
	key := sortedKey(&row)
	query := url.Values{"object": {"abc"}, "limit": {"2"}}
	for _, damage := range []func(*bolt.Bucket) error{
		func(b *bolt.Bucket) error { return b.Delete(key) },
		func(b *bolt.Bucket) error { return b.Delete(objectPrefix(row.Object.ID)) },
		func(b *bolt.Bucket) error { return b.Put(objectPrefix(row.Object.ID), []byte("bad")) },
		func(b *bolt.Bucket) error { return b.Put(key, []byte("short")) },
		func(b *bolt.Bucket) error { m := bytes.Clone(b.Get(key)); m[4] ^= 1; return b.Put(key, m) },
		func(b *bolt.Bucket) error { m := bytes.Clone(b.Get(key)); m[len(m)-1] = 'x'; return b.Put(key, m) },
		func(b *bolt.Bucket) error { return b.SetSequence(0) },
	} {
		q.update(t, func(tx *bolt.Tx) error { return damage(tx.Bucket([]byte(orderBucket))) })
		before := q.scanned
		if got := comparePages(t, query, q, a); got.Partial || q.scanned != before+1 || a.scanned != 0 {
			t.Fatal("missing local scan fallback")
		}
		q.update(t, rebuildFixture)
	}
	q.update(t, func(tx *bolt.Tx) error {
		// Never accept a corrupt primary projection just because the metadata is valid.
		return tx.Bucket([]byte(IndexBucket)).Put([]byte("rows\x00"+row.ID), []byte("invalid"))
	})
	if got := comparePages(t, query, q, a); !got.Partial || len(got.Errors) != 1 || got.Errors[0].Source != "quality" || got.NextCursor != "" || got.Counts.Total != 7 || len(got.Items) != 2 {
		t.Fatalf("partial result lost domain isolation: %+v", got.Counts)
	}
	q.update(t, rebuildFixture)
	q.update(t, func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte("rows")) })
	if got := comparePages(t, nil, q, a); !got.Partial || got.Counts.Total != 40 || got.NextCursor != "" {
		t.Fatal("missing source was trusted")
	}
	p := a.provider(true)
	p.Ordered.View = func(fn func(*bolt.Tx) error) error {
		if err := a.db.View(fn); err != nil {
			return err
		}
		return errors.New("injected late failure")
	}
	page, err := Query(nil, []Provider{p, {Name: "quality"}}, time.Time{})
	if err != nil || !page.Partial || len(page.Errors) != 2 || len(page.Items) != 0 || page.Counts.Total != 0 {
		t.Fatal("partial page escaped")
	}
}

func TestOrderFallbackOnStateChangeAndUnsupportedKeys(t *testing.T) {
	q := newOrderFixture(t, "quality", 42)
	for _, stopAt := range []int{1, 2} {
		p := q.provider(true)
		calls := 0
		p.Ordered.Available = func() bool { calls++; return calls < stopAt }
		scan := p.Scan
		p.Scan = func(emit func(Summary) error) error {
			return scan(func(row Summary) error { row.Active = false; row.NeedsAttention = true; return emit(row) })
		}
		got, err := Query(url.Values{"state": {"attention"}}, []Provider{p}, time.Time{})
		if err != nil || got.Partial || got.Counts != (Counts{Total: 42, Attention: 42}) || calls != stopAt {
			t.Fatal("inactive source used stale flags")
		}
	}
	if q.scanned != 2 {
		t.Fatal("missing fallback")
	}
	row := fixtureRow("quality", 1)
	row.ID = "different"
	q.update(t, func(tx *bolt.Tx) error { return fixtureStore(tx, row, true) })
	if page := comparePages(t, nil, q); page.Counts.Total != 43 || q.scanned != 3 {
		t.Fatal("duplicate order key overwrote original")
	}
	q.update(t, rebuildFixture)
	if page := comparePages(t, nil, q); page.Counts.Total != 43 || q.scanned != 4 {
		t.Fatal("duplicate after rebuild lost row")
	}
	q.update(t, func(tx *bolt.Tx) error {
		if err := tx.Bucket([]byte("rows")).Delete([]byte(row.ID)); err != nil {
			return err
		}
		if err := rebuildFixture(tx); err != nil {
			return err
		}
		big := fixtureRow("quality", 1)
		big.Object.ID = strings.Repeat("x", bolt.MaxKeySize)
		return fixtureStore(tx, big, true)
	})
	if page := comparePages(t, nil, q); page.Counts.Total != 42 || q.scanned != 5 {
		t.Fatal("oversized derived key prevented old-path update")
	}
	q.update(t, rebuildFixture)
	if page := comparePages(t, nil, q); page.Counts.Total != 42 || q.scanned != 6 {
		t.Fatal("oversized key failed on reopen")
	}
}

func TestOrderIndexBoundedDecodeAtScale(t *testing.T) {
	f := newOrderFixture(t, "quality", 10000)
	page := comparePages(t, url.Values{"limit": {"30"}, "object": {"a"}}, f)
	if len(page.Items) != 30 || !page.HasMore || page.Counts.Total != 1667 || f.scanned != 0 || f.visited != 1667 || f.decoded != 31 {
		t.Fatalf("total=%d scans=%d visited=%d decoded=%d", page.Counts.Total, f.scanned, f.visited, f.decoded)
	}
}
