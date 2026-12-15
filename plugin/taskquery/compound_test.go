package taskquery

import (
	"errors"
	"net/url"
	"reflect"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func TestCompoundObjectFiltersReadOnlyTheMatchingObject(t *testing.T) {
	quality := newOrderFixture(t, "quality", 10000)
	accounts := newOrderFixture(t, "accounts", 383)
	for _, filter := range []url.Values{
		{"object": {"a"}, "kind": {"manual_test"}},
		{"object": {"abc"}, "source": {"scheduled"}},
		{"object": {"abc\x00x"}, "q": {"synthetic ENTRY"}},
		{"object": {"测试"}, "q": {"ENTRY"}, "kind": {"manual_test"}, "source": {"manual"}, "state": {"attention"}},
		{"object": {"A"}, "q": {"no matches"}},
	} {
		filter.Set("limit", "30")
		for step := 0; step < 4; step++ {
			quality.visited, quality.decoded = 0, 0
			page := comparePages(t, filter, quality, accounts)
			if page.Partial || quality.scanned != 0 || accounts.scanned != 0 || quality.visited < 1666 || quality.visited > 1667 || quality.decoded != quality.visited {
				t.Fatalf("compound query should only visit its object, scans %d, visits %d, decodes %d", quality.scanned, quality.visited, quality.decoded)
			}
			if !page.HasMore {
				break
			}
			if page.NextCursor == "" {
				t.Fatal("missing cursor")
			}
			filter.Set("cursor", page.NextCursor)
		}
	}
}

func TestCompoundObjectFilterRespectsRetentionAndCorruption(t *testing.T) {
	f := newOrderFixture(t, "quality", 600)
	q := url.Values{"object": {"a"}, "q": {"synthetic"}, "limit": {"7"}}
	first := comparePages(t, q, f)
	if first.Counts.Total != 100 || f.scanned != 0 {
		t.Fatal("unexpected initial population or full scan")
	}
	row := fixtureRow("quality", 1)
	f.update(t, func(tx *bolt.Tx) error { return tx.Bucket([]byte("rows")).Delete([]byte(row.ID)) })
	if page := comparePages(t, q, f); page.Counts.Total != 99 || f.scanned != 0 {
		t.Fatal("stale projection became visible")
	}
	// The original projection is still sound when just the order checksum breaks.
	f.update(t, func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(orderBucket))
		key := sortedKey(&row)
		raw := append([]byte(nil), b.Get(key)...)
		raw[0] ^= 1
		return b.Put(key, raw)
	})
	fallback := comparePages(t, q, f)
	if f.scanned != 1 || fallback.Counts.Total != 99 {
		t.Fatal("a damaged derived order did not fall back")
	}
	f.update(t, rebuildFixture)
	if after := comparePages(t, q, f); !reflect.DeepEqual(fallback, after) || f.scanned != 1 {
		t.Fatal("rebuild mismatch")
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	f.open(t)
	if after := comparePages(t, q, f); !reflect.DeepEqual(fallback, after) || f.scanned != 1 {
		t.Fatal("restart mismatch")
	}
}

func TestCompoundObjectFilterIsAtomicAcrossProviders(t *testing.T) {
	f := newOrderFixture(t, "quality", 150)
	other := newOrderFixture(t, "accounts", 150)
	broken := f.provider(true)
	broken.Ordered.Resolve = func(tx *bolt.Tx, row *Summary) error { return errors.New("synthetic parent unavailable") }
	page, err := Query(url.Values{"object": {"abc"}, "source": {"manual"}, "limit": {"3"}}, []Provider{broken, other.provider(true)}, time.Now())
	if err != nil || !page.Partial || len(page.Errors) != 1 || page.Errors[0].Source != "quality" || page.NextCursor != "" || len(page.Items) != 3 {
		t.Fatal("bad partial result")
	}
	for _, row := range page.Items {
		if row.Domain != "accounts" {
			t.Fatal("leaked partial provider")
		}
	}
	f.scanned = 0
	volatile := f.provider(true)
	calls := 0
	volatile.Ordered.Available = func() bool { calls++; return calls == 1 }
	page, err = Query(url.Values{"object": {"abc"}, "kind": {"manual_test"}}, []Provider{volatile}, time.Now())
	if err != nil || page.Partial || calls != 2 || f.scanned != 1 || page.Counts.Total != 25 {
		t.Fatal("an unavailable provider did not recheck its view")
	}
}

func TestScanIndexChecksEachLiveAuthorityAndKeepsBucketBoundaries(t *testing.T) {
	f := newOrderFixture(t, "quality", 0)
	f.update(t, func(tx *bolt.Tx) error {
		for _, name := range []string{"a", "aa", "z"} {
			b, err := tx.CreateBucket([]byte(name))
			if err != nil {
				return err
			}
			for i := 0; i < 6; i++ {
				row := fixtureRow("quality", i)
				row.Ref = name + ":" + row.ID
				if err = b.Put([]byte(row.ID), []byte{1}); err != nil {
					return err
				}
				if err = PutIndex(tx, name, row.ID, &row); err != nil {
					return err
				}
				if i == 1 || i == 5 {
					if err = b.Delete([]byte(row.ID)); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	check := func(tx *bolt.Tx) error {
		var names []string
		if err := ScanIndex(tx, func(r Summary) error { names = append(names, r.Ref); return nil }); err != nil {
			return err
		}
		if !reflect.DeepEqual(names, []string{"a:0000", "a:0002", "a:0003", "a:0004", "aa:0000", "aa:0002", "aa:0003", "aa:0004", "z:0000", "z:0002", "z:0003", "z:0004"}) {
			t.Fatal("deleted rows, cross-bucket or seek mismatch")
		}
		count := 0
		err := ScanSourceIndex(tx, "aa", "000", func(row Summary) error {
			count++
			if row.Ref[:3] != "aa:" {
				t.Fatal("wrong prefix")
			}
			return nil
		})
		if err != nil || count != 4 {
			t.Fatal("source view mismatch")
		}
		return nil
	}
	if err := f.db.View(check); err != nil {
		t.Fatal(err)
	}
	f.update(t, check)
	f.update(t, func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte("aa")) })
	err := f.db.View(func(tx *bolt.Tx) error { return ScanIndex(tx, func(row Summary) error { return nil }) })
	if err == nil {
		t.Fatal("missing source was treated as empty")
	}
}
