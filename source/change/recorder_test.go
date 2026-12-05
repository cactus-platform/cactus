package change

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/cactus-platform/cactus/id/crn"
)

type memBlobs map[string][]byte

func (m memBlobs) Put(_ context.Context, k string, d []byte) error { m[k] = d; return nil }

type memIndex struct{ changes []Change }

func (m *memIndex) Find(_ context.Context, p crn.CRN, h string) (Change, error) {
	for _, c := range m.changes {
		if c.Project == p && c.Hash == h {
			return c, nil
		}
	}
	return Change{}, ErrNotFound
}
func (m *memIndex) Save(_ context.Context, c Change) error {
	m.changes = append(m.changes, c)
	return nil
}

func TestRecordIsIdempotent(t *testing.T) {
	blobs, idx := memBlobs{}, &memIndex{}
	now := time.Unix(1_750_000_000, 0)
	rec := Recorder{Blobs: blobs, Index: idx, Now: func() time.Time { return now }}
	project := crn.New(crn.ServiceProject, "", crn.NewUUID(), crn.TypeProject)

	src, err := NewZipSource(bytes.NewReader(makeZip(t, map[string]string{"a.py": "x"})))
	if err != nil {
		t.Fatal(err)
	}
	first, err := rec.Record(context.Background(), project, src)
	if err != nil {
		t.Fatal(err)
	}
	if first.Kind != KindZip || !first.CreatedAt.Equal(now) || len(blobs) != 1 {
		t.Fatalf("unexpected change %+v, blobs=%d", first, len(blobs))
	}
	if _, ok := blobs[first.SnapshotKey]; !ok {
		t.Fatal("snapshot not stored under SnapshotKey")
	}
	second, err := rec.Record(context.Background(), project, src)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID || len(idx.changes) != 1 || len(blobs) != 1 {
		t.Fatalf("second record must reuse the first: %+v", second)
	}

	other := crn.New(crn.ServiceProject, "", project.Tenant, crn.TypeProject)
	third, _ := rec.Record(context.Background(), other, src)
	if third.ID == first.ID {
		t.Fatal("same content in another project must be a new Change")
	}
}
