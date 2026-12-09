package store

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/etcd/api/v3/etcdserverpb"
	"go.etcd.io/etcd/api/v3/mvccpb"
	etcdv3 "go.etcd.io/etcd/client/v3"
	"go.uber.org/mock/gomock"
)

func TestWatcher_ResumeFromLastDeliveredRevision(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := NewMockEtcdWatcher(gomock.NewController(t))
		first := make(chan etcdv3.WatchResponse, 2)
		resumed := make(chan etcdv3.WatchResponse, 2)
		afterProgress := make(chan etcdv3.WatchResponse, 1)
		gomock.InOrder(
			mock.EXPECT().Snapshot(gomock.Any()).Return(&etcdv3.GetResponse{Header: &etcdserverpb.ResponseHeader{Revision: 10}}, nil),
			mock.EXPECT().WatchChan(gomock.Any(), int64(11)).Return(etcdv3.WatchChan(first)),
			mock.EXPECT().WatchChan(gomock.Any(), int64(12)).Return(etcdv3.WatchChan(resumed)),
			mock.EXPECT().WatchChan(gomock.Any(), int64(16)).Return(etcdv3.WatchChan(afterProgress)),
		)
		reg := registerTestWatcher(t, mock, "/prefix")
		one := &etcdv3.Event{Type: mvccpb.PUT, Kv: &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/one"), ModRevision: 11}}
		two := &etcdv3.Event{Type: mvccpb.PUT, Kv: &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/two"), ModRevision: 11}}
		missed := &etcdv3.Event{Type: mvccpb.PUT, Kv: &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/missed"), ModRevision: 12}}

		// The response header is ahead of the historical transaction. Both
		// events at revision 11 must arrive, and we must still replay revision 12.
		first <- etcdv3.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: 15}, Events: []*etcdv3.Event{one, two}}
		first <- etcdv3.WatchResponse{Canceled: true, CancelReason: "watch stream terminated"}
		close(first)
		resumed <- etcdv3.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: 15}, Events: []*etcdv3.Event{missed}}
		resumed <- etcdv3.WatchResponse{Header: &etcdserverpb.ResponseHeader{Revision: 15}}
		close(resumed)

		time.Sleep(2 * watchRetryDelay)
		synctest.Wait()
		require.Len(t, reg.EventChan(), 3)
		assert.Same(t, one, <-reg.EventChan())
		assert.Same(t, two, <-reg.EventChan())
		assert.Same(t, missed, <-reg.EventChan())
	})
}

func TestWatcher_ReconcileAfterCompaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := NewMockEtcdWatcher(gomock.NewController(t))
		first := make(chan etcdv3.WatchResponse, 2)
		resumed := make(chan etcdv3.WatchResponse, 1)
		removed := &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/removed"), ModRevision: 9, Value: []byte("removed")}
		old := &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/changed"), ModRevision: 11, Value: []byte("old")}
		updated := &mvccpb.KeyValue{Key: old.Key, ModRevision: 45, Value: []byte("updated")}
		added := &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/added"), ModRevision: 49, Value: []byte("added")}
		stable := &mvccpb.KeyValue{Key: []byte("/sc-net/prefix/stable"), ModRevision: 8, Value: []byte("stable")}
		gomock.InOrder(
			mock.EXPECT().Snapshot(gomock.Any()).Return(&etcdv3.GetResponse{
				Header: &etcdserverpb.ResponseHeader{Revision: 10}, Kvs: []*mvccpb.KeyValue{removed, stable},
			}, nil),
			mock.EXPECT().WatchChan(gomock.Any(), int64(11)).Return(etcdv3.WatchChan(first)),
			mock.EXPECT().Snapshot(gomock.Any()).Return(&etcdv3.GetResponse{
				Header: &etcdserverpb.ResponseHeader{Revision: 50}, Kvs: []*mvccpb.KeyValue{added, updated, stable},
			}, nil),
			mock.EXPECT().WatchChan(gomock.Any(), int64(51)).Return(etcdv3.WatchChan(resumed)),
		)
		reg := registerTestWatcher(t, mock, "/prefix")
		synctest.Wait()
		// The initial snapshot may have finished before registration; discard
		// any startup PUTs to keep the assertions focused on recovery.
		for len(reg.EventChan()) != 0 {
			<-reg.EventChan()
		}
		first <- etcdv3.WatchResponse{Events: []*etcdv3.Event{{Type: mvccpb.PUT, Kv: old}}}
		synctest.Wait()
		require.Len(t, reg.EventChan(), 1)
		require.Same(t, old, (<-reg.EventChan()).Kv)

		first <- etcdv3.WatchResponse{Canceled: true, CompactRevision: 48}
		close(first)
		time.Sleep(watchRetryDelay)
		synctest.Wait()
		require.Len(t, reg.EventChan(), 4)
		var previous []*mvccpb.KeyValue
		for range 2 {
			event := <-reg.EventChan()
			assert.Equal(t, mvccpb.DELETE, event.Type)
			require.NotNil(t, event.PrevKv)
			assert.Equal(t, event.PrevKv.Key, event.Kv.Key)
			previous = append(previous, event.PrevKv)
		}
		assert.ElementsMatch(t, []*mvccpb.KeyValue{removed, old}, previous)
		for _, kv := range []*mvccpb.KeyValue{added, updated} {
			event := <-reg.EventChan()
			assert.Equal(t, mvccpb.PUT, event.Type)
			assert.Same(t, kv, event.Kv)
		}
	})
}
