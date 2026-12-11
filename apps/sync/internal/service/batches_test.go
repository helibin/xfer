package service

import (
	"slices"
	"testing"

	"registry-sync/internal/model"
)

func TestBatchesCursorFiltersAndFullTasks(t *testing.T) {
	_, source := fakeRegistry(t)
	_, target := fakeRegistry(t)
	s := openTest(t, testConfig(t, source, target), nil)
	ctx := t.Context()
	if err := execute(ctx, s.db, `INSERT INTO source_tags VALUES
		('source','demo','stable','sha256:digest',1,123),('source','demo','next','sha256:digest',1,123),
		('other','demo','stable','sha256:digest',1,123),('source','demox','stable','sha256:digest',1,123);
		INSERT INTO batches(id,source,repository,tag,digest,generation,revision,state,round,created_at,finished_at) VALUES
		(1,'source','demo','stable','sha256:digest',1,'revision','failed',0,123,456),
		(2,'source','demo','stable','sha256:digest',1,'revision','partial_failed',1,123,456),
		(3,'source','demo','next','sha256:digest',1,'revision','failed',0,123,456),
		(4,'other','demo','stable','sha256:digest',1,'revision','failed',0,123,456),
		(5,'source','demox','stable','sha256:digest',1,'revision','failed',0,123,456),
		(6,'source','demo','stable','sha256:digest',1,'revision','failed',2,123,456),
		(7,'source','demo','stable','sha256:digest',1,'revision','failed',3,123,456);
		INSERT INTO target_tasks(batch_id,target,repository,state) VALUES
		(1,'target','demo','failed'),(2,'target','demo','failed'),(3,'target','demo','failed'),(4,'target','demo','failed'),
		(5,'target','demox','failed'),(6,'target','demo','failed'),(6,'other','demo','succeeded'),(7,'targetx','demo','failed')`); err != nil {
		t.Fatal(err)
	}
	filter := model.BatchFilter{Limit: 1, Source: "source", Target: "target", Repository: "demo", Tag: "stable", State: "failed"}
	first, err := s.Batches(ctx, filter)
	if err != nil || len(first.Items) != 1 || first.Items[0].ID != 6 || first.NextBeforeID != 6 || len(first.Items[0].Tasks) != 2 {
		t.Fatalf("first page: %+v, %v", first, err)
	}
	item := first.Items[0]
	if item.CreatedAt.UnixMilli() != 123 || item.FinishedAt == nil || item.FinishedAt.UnixMilli() != 456 {
		t.Fatalf("timestamps: %+v", item)
	}
	filter.BeforeID = first.NextBeforeID
	second, err := s.Batches(ctx, filter)
	if err != nil || len(second.Items) != 1 || second.Items[0].ID != 1 || second.NextBeforeID != 0 {
		t.Fatalf("second page: %+v, %v", second, err)
	}
	filter.BeforeID = 1
	empty, err := s.Batches(ctx, filter)
	if err != nil || empty.Items == nil || len(empty.Items) != 0 || empty.NextBeforeID != 0 {
		t.Fatalf("empty page: %+v, %v", empty, err)
	}
	all, err := s.Batches(ctx, model.BatchFilter{})
	var ids []int64
	for _, b := range all.Items {
		ids = append(ids, b.ID)
	}
	if err != nil || !slices.Equal(ids, []int64{7, 6, 5, 4, 3, 2, 1}) || all.NextBeforeID != 0 {
		t.Fatalf("all: %v, %v", ids, err)
	}
}
