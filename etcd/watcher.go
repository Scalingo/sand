package etcd

import (
	"context"

	etcdv3 "go.etcd.io/etcd/client/v3"

	"github.com/Scalingo/go-utils/errors/v3"
)

type Watcher struct {
	client *etcdv3.Client
	prefix string
}

func NewWatcher(ctx context.Context, prefix string) (Watcher, error) {
	client, err := NewClient(ctx)
	if err != nil {
		return Watcher{}, errors.Wrapf(ctx, err, "create etcd client")
	}
	return Watcher{
		client: client,
		prefix: prefix,
	}, nil
}

func (w Watcher) WatchChan(ctx context.Context, revision int64) etcdv3.WatchChan {
	return w.client.Watch(ctx, w.prefix, etcdv3.WithPrefix(), etcdv3.WithRev(revision), etcdv3.WithProgressNotify())
}

func (w Watcher) Snapshot(ctx context.Context) (*etcdv3.GetResponse, error) {
	snapshot, err := w.client.Get(ctx, w.prefix, etcdv3.WithPrefix())
	if err != nil {
		return nil, errors.Wrap(ctx, err, "read etcd watch prefix")
	}
	return snapshot, nil
}

func (w Watcher) Close(ctx context.Context) error {
	err := w.client.Close()
	if err != nil {
		return errors.Wrapf(ctx, err, "close etcd client")
	}

	return nil
}
