package overlay

import (
	"bytes"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"go.uber.org/mock/gomock"

	"github.com/Scalingo/go-utils/errors/v3"
	"github.com/Scalingo/sand/api/params"
	"github.com/Scalingo/sand/api/types"
	"github.com/Scalingo/sand/test/mocks/netlinkmock"
)

func TestCreateVethPairSetsPeerMACAtCreation(t *testing.T) {
	ctx := t.Context()
	host := netlinkmock.NewMockHandler(gomock.NewController(t))
	mac := net.HardwareAddr{0x02, 0x84, 0x0a, 0xf0, 0x0b, 0x03}
	overlay := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "overlay"}}
	target := &netlink.Veth{LinkAttrs: netlink.LinkAttrs{Name: "target"}}
	endpoint := overlayEndpoint{
		endpoint:    types.Endpoint{TargetVethMAC: mac.String()},
		hostnlh:     host,
		overlaynsfd: 42,
	}

	gomock.InOrder(
		host.EXPECT().LinkByName(gomock.Any()).Return(nil, errors.New(ctx, "link not found")).Times(2),
		host.EXPECT().LinkAdd(gomock.Cond(func(veth *netlink.Veth) bool {
			return bytes.Equal(veth.PeerHardwareAddr, mac)
		})),
		host.EXPECT().LinkByName(gomock.Any()).Return(overlay, nil),
		host.EXPECT().LinkSetNsFd(overlay, int(endpoint.overlaynsfd)),
		host.EXPECT().LinkByName(gomock.Any()).Return(target, nil),
	)

	overlayLink, targetLink, err := endpoint.createVethPair(ctx, params.EndpointActivate{})
	require.NoError(t, err)
	require.Same(t, overlay, overlayLink)
	require.Same(t, target, targetLink)
}
