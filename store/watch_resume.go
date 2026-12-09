// etcd watch recovery
//
//   Startup or compaction -> Snapshot at R -> Reconcile cache -> Watch from R + 1
//   Other watch failure   -> Retry from the saved next revision
//   Context canceled      -> Stop

package store

import (
	"context"
	"time"

	"go.etcd.io/etcd/api/v3/mvccpb"
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	etcdv3 "go.etcd.io/etcd/client/v3"

	"github.com/Scalingo/go-utils/errors/v3"
	"github.com/Scalingo/go-utils/logger"
)

const (
	watchRetryDelay      = time.Second
	watchSnapshotTimeout = 5 * time.Second
)

// watchCursor holds the next revision to request and the last known values of
// the watched keys. A zero revision means a snapshot is needed.
type watchCursor struct {
	nextRevision int64
	values       map[string]*mvccpb.KeyValue
}

// watchModifications retries the watch until the context is canceled. It takes
// a snapshot at startup or after compaction; other failures leave the cursor
// intact so the watch can resume without rereading the prefix.
func (w Watcher) watchModifications(ctx context.Context) {
	log := logger.Get(ctx)
	var cursor watchCursor
	for ctx.Err() == nil {
		var err error
		if cursor.nextRevision == 0 {
			err = w.refreshWatchSnapshot(ctx, &cursor)
		}
		if err == nil {
			err = w.watchFromRevision(ctx, &cursor)
		}
		if ctx.Err() != nil {
			return
		}

		log.WithError(err).WithField("next_revision", cursor.nextRevision).Info("Retry etcd watch")
		select {
		case <-ctx.Done():
			return
		case <-time.After(watchRetryDelay):
		}
	}
}

// watchFromRevision runs one watch attempt. If etcd has compacted the requested
// revision, it clears the revision to force a fresh snapshot but keeps the
// cached values so they can be compared with the snapshot.
func (w Watcher) watchFromRevision(ctx context.Context, cursor *watchCursor) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	responses := w.etcdWatcher.WatchChan(ctx, cursor.nextRevision)
	for {
		select {
		case <-ctx.Done():
			return errors.Wrap(ctx, ctx.Err(), "watch etcd prefix")
		case response, ok := <-responses:
			if !ok {
				return errors.New(ctx, "etcd watch channel closed")
			}
			err := response.Err()
			if err != nil {
				if errors.Is(err, rpctypes.ErrCompacted) {
					cursor.nextRevision = 0
				}
				return errors.Wrap(ctx, err, "receive etcd watch events")
			}
			err = w.dispatchWatchResponse(ctx, cursor, response)
			if err != nil {
				return err
			}
		}
	}
}

// dispatchWatchResponse forwards events to matching registrations before
// updating the cached values and recording where to resume the watch.
func (w Watcher) dispatchWatchResponse(ctx context.Context, cursor *watchCursor, response etcdv3.WatchResponse) error {
	for _, event := range response.Events {
		err := w.dispatchWatchEvent(ctx, event)
		if err != nil {
			return err
		}
		key := string(event.Kv.Key)
		if event.Type == mvccpb.DELETE {
			delete(cursor.values, key)
		} else {
			cursor.values[key] = event.Kv
		}
		cursor.nextRevision = max(cursor.nextRevision, event.Kv.ModRevision+1)
	}
	// A replay response's header can be newer than its events. Only a
	// progress notification proves we've caught up to its header revision.
	if response.IsProgressNotify() {
		cursor.nextRevision = max(cursor.nextRevision, response.Header.GetRevision()+1)
	}
	return nil
}

// refreshWatchSnapshot compares the cached values with a point-in-time read.
// It sends DELETEs for removed or changed keys before sending PUTs for new or
// changed keys, leaving unchanged keys alone. The next watch starts just after
// the snapshot revision so it can pick up updates made after the read.
func (w Watcher) refreshWatchSnapshot(ctx context.Context, cursor *watchCursor) error {
	readCtx, cancel := context.WithTimeout(ctx, watchSnapshotTimeout)
	snapshot, err := w.etcdWatcher.Snapshot(readCtx)
	cancel()
	if err != nil {
		return errors.Wrap(ctx, err, "refresh etcd watch snapshot")
	}

	current := make(map[string]*mvccpb.KeyValue, len(snapshot.Kvs))
	for _, kv := range snapshot.Kvs {
		current[string(kv.Key)] = kv
	}
	// Remove stale state before replaying new values. The previous value is
	// needed for DELETEs because etcd has already compacted that history.
	for key, previous := range cursor.values {
		kv := current[key]
		if kv != nil && kv.ModRevision == previous.ModRevision {
			continue
		}
		event := &etcdv3.Event{
			Type:   mvccpb.DELETE,
			Kv:     &mvccpb.KeyValue{Key: previous.Key, ModRevision: snapshot.Header.GetRevision()},
			PrevKv: previous,
		}
		err = w.dispatchWatchEvent(ctx, event)
		if err != nil {
			return err
		}
	}
	for _, kv := range snapshot.Kvs {
		previous := cursor.values[string(kv.Key)]
		if previous != nil && previous.ModRevision == kv.ModRevision {
			continue
		}
		err = w.dispatchWatchEvent(ctx, &etcdv3.Event{Type: mvccpb.PUT, Kv: kv})
		if err != nil {
			return err
		}
	}

	cursor.values = current
	cursor.nextRevision = snapshot.Header.GetRevision() + 1
	return nil
}
