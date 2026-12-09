package store

import (
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	etcdv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/mock/gomock"

	"github.com/Scalingo/sand/config"
)

func TestWatcher_Register(t *testing.T) {
	cases := map[string]struct {
		registrationKey string
		expect          func(t *testing.T, in chan etcdv3.WatchResponse, r Registration)
	}{
		"Deliver an event for a subkey": {
			registrationKey: "/prefix/subkey1",
			expect: func(t *testing.T, in chan etcdv3.WatchResponse, r Registration) {
				in <- etcdv3.WatchResponse{
					Events: []*etcdv3.Event{{
						Kv:   &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/subkey1/key1"), ModRevision: 11},
						Type: mvccpb.PUT,
					}},
				}
				synctest.Wait()
				require.Len(t, r.EventChan(), 1)
				event := <-r.EventChan()
				assert.Equal(t, "/sc-net/prefix/subkey1/key1", string(event.Kv.Key))
				assert.Equal(t, mvccpb.PUT, event.Type)
			},
		},
		"Close the event channel on unregistration": {
			registrationKey: "/prefix/subkey2",
			expect: func(t *testing.T, in chan etcdv3.WatchResponse, r Registration) {
				r.Unregister()
				in <- etcdv3.WatchResponse{
					Events: []*etcdv3.Event{{
						Kv: &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/subkey2/key1"), ModRevision: 11},
					}},
				}
				synctest.Wait()
				select {
				case _, ok := <-r.EventChan():
					assert.False(t, ok)
				default:
					t.Error("event channel is not closed")
				}
			},
		},
	}

	for title, c := range cases {
		t.Run(title, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				etcdWatcher := NewMockEtcdWatcher(gomock.NewController(t))
				incomingEvents := make(chan etcdv3.WatchResponse, 1)
				gomock.InOrder(
					etcdWatcher.EXPECT().Snapshot(gomock.Any()).Return(&etcdv3.GetResponse{Header: &etcdserverpb.ResponseHeader{Revision: 10}}, nil),
					etcdWatcher.EXPECT().WatchChan(gomock.Any(), int64(11)).Return(etcdv3.WatchChan(incomingEvents)),
				)
				reg := registerTestWatcher(t, etcdWatcher, c.registrationKey)
				c.expect(t, incomingEvents, reg)
			})
		})
	}
}

func registerTestWatcher(t *testing.T, etcdWatcher *MockEtcdWatcher, key string) Registration {
	t.Helper()

	etcdWatcher.EXPECT().Close(gomock.Any()).Return(nil)
	w, err := NewWatcher(t.Context(), &config.Config{EtcdPrefix: "/sc-net"}, WithEtcdWatcher(etcdWatcher), WithPrefix("/prefix"))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, w.Close(t.Context()))
	})
	reg, err := w.Register(t.Context(), key)
	require.NoError(t, err)
	return reg
}
