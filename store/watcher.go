package store

import (
	"context"
	"strings"
	"sync"

	etcdv3 "go.etcd.io/etcd/client/v3"

	"github.com/sirupsen/logrus"

	"github.com/Scalingo/go-utils/errors/v3"
	"github.com/Scalingo/go-utils/logger"
	"github.com/Scalingo/sand/config"
	"github.com/Scalingo/sand/etcd"
)

type EtcdWatcher interface {
	WatchChan(ctx context.Context, revision int64) etcdv3.WatchChan
	Snapshot(ctx context.Context) (*etcdv3.GetResponse, error)
	Close(ctx context.Context) error
}

type Registration interface {
	EventChan() <-chan *etcdv3.Event
	Unregister()
}

type registration struct {
	eventChan chan *etcdv3.Event
	Watcher   Watcher
	key       string
}

func (r registration) EventChan() <-chan *etcdv3.Event {
	return r.eventChan
}

func (r registration) Unregister() {
	r.Watcher.unregister(r.key)
}

type Watcher struct {
	config         *config.Config
	prefix         string
	etcdWatcher    EtcdWatcher
	registrations  map[string]registration
	registrationsM *sync.RWMutex
	cancel         context.CancelFunc
	done           chan struct{}
}

type WatcherOpt func(w *Watcher)

func WithPrefix(prefix string) WatcherOpt {
	return func(w *Watcher) {
		prefix = prefixedKey(w.config, prefix)
		w.prefix = prefix
	}
}

func WithEtcdWatcher(etcdWatcher EtcdWatcher) WatcherOpt {
	return func(w *Watcher) {
		w.etcdWatcher = etcdWatcher
	}
}

func NewWatcher(ctx context.Context, config *config.Config, opts ...WatcherOpt) (Watcher, error) {
	log := logger.Get(ctx)
	w := Watcher{
		config:         config,
		registrations:  make(map[string]registration),
		registrationsM: &sync.RWMutex{},
	}

	for _, opt := range opts {
		opt(&w)
	}

	if w.prefix == "" {
		w.prefix = prefixedKey(w.config, "/")
	}

	log.Infof("create endpoints Watcher on prefix %v", w.prefix)

	if w.etcdWatcher == nil {
		etcdWatcher, err := etcd.NewWatcher(ctx, w.prefix)
		if err != nil {
			return Watcher{}, errors.Wrapf(ctx, err, "create etcd Watcher on %v", w.prefix)
		}
		w.etcdWatcher = etcdWatcher
	}

	watchCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.done = make(chan struct{})
	go func() {
		defer close(w.done)
		w.watchModifications(watchCtx)
	}()

	return w, nil
}

func (w Watcher) dispatchWatchEvent(ctx context.Context, event *etcdv3.Event) error {
	key := string(event.Kv.Key)
	ctx, log := logger.WithFieldsToCtx(ctx, logrus.Fields{
		"event_key":  key,
		"event_type": event.Type,
	})
	log.Debug("Dispatch etcd watch event")

	w.registrationsM.RLock()
	defer w.registrationsM.RUnlock()
	for prefix, registration := range w.registrations {
		ctx, log := logger.WithFieldToCtx(ctx, "registration_prefix", prefix)
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		select {
		case registration.eventChan <- event:
			log.Info("Deliver etcd watch event")
		case <-ctx.Done():
			return errors.Wrap(ctx, ctx.Err(), "deliver etcd watch event")
		}
	}
	return nil
}

func (w Watcher) Register(ctx context.Context, key string) (Registration, error) {
	w.registrationsM.Lock()
	defer w.registrationsM.Unlock()

	select {
	case <-w.done:
		return nil, errors.New(ctx, "register on closed etcd watcher")
	default:
	}

	key = prefixedKey(w.config, key)

	if _, ok := w.registrations[key]; ok {
		return registration{}, errors.Errorf(ctx, "etcd Watcher registration already exists: %v", key)
	}

	c := make(chan *etcdv3.Event, 10)
	r := registration{
		key:       key,
		eventChan: c,
		Watcher:   w,
	}
	w.registrations[key] = r

	return r, nil
}

func (w Watcher) unregister(key string) {
	w.registrationsM.Lock()
	defer w.registrationsM.Unlock()

	r, ok := w.registrations[key]
	if !ok {
		return
	}
	close(r.eventChan)
	delete(w.registrations, key)
}

func (w Watcher) Close(ctx context.Context) error {
	w.cancel()
	<-w.done

	w.registrationsM.Lock()
	for key, r := range w.registrations {
		close(r.eventChan)
		delete(w.registrations, key)
	}
	w.registrationsM.Unlock()

	return w.etcdWatcher.Close(ctx)
}
