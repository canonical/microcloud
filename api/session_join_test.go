package api

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/canonical/microcloud/microcloud/api/types"
	"github.com/canonical/microcloud/microcloud/service"
)

type fakeService struct {
	service.Service

	serviceType types.ServiceType
	version     string
	versionErr  error
}

func (f fakeService) Type() types.ServiceType {
	return f.serviceType
}

func (f fakeService) GetVersion(ctx context.Context) (string, error) {
	if f.versionErr != nil {
		return "", f.versionErr
	}

	return f.version, nil
}

func TestValidateIntent(t *testing.T) {
	t.Parallel()

	initiatorServices := func(cephErr error) *service.Handler {
		return &service.Handler{
			Services: map[types.ServiceType]service.Service{
				types.MicroCloud: fakeService{serviceType: types.MicroCloud, version: "3.4.0"},
				types.LXD:        fakeService{serviceType: types.LXD, version: "6.10"},
				types.MicroCeph:  fakeService{serviceType: types.MicroCeph, version: "20.2.1", versionErr: cephErr},
				types.MicroOVN:   fakeService{serviceType: types.MicroOVN, version: "26.03"},
			},
		}
	}

	cases := []struct {
		desc           string
		handler        *service.Handler
		intentServices map[types.ServiceType]string
		errContains    string
	}{
		{
			desc:    "All services match",
			handler: initiatorServices(nil),
			intentServices: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.LXD:        "6.10",
				types.MicroCeph:  "20.2.1",
				types.MicroOVN:   "26.03",
			},
		},
		{
			desc:    "Joiner omits optional MicroCeph",
			handler: initiatorServices(nil),
			intentServices: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.LXD:        "6.10",
				types.MicroOVN:   "26.03",
			},
		},
		{
			desc:    "Joiner missing required LXD",
			handler: initiatorServices(nil),
			intentServices: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.MicroCeph:  "20.2.1",
				types.MicroOVN:   "26.03",
			},
			errContains: `missing services (LXD)`,
		},
		{
			desc:    "Joiner missing MicroOVN",
			handler: initiatorServices(nil),
			intentServices: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.LXD:        "6.10",
				types.MicroCeph:  "20.2.1",
			},
			errContains: `missing services (MicroOVN)`,
		},
		{
			desc:    "Joiner has mismatched MicroCeph version",
			handler: initiatorServices(nil),
			intentServices: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.LXD:        "6.10",
				types.MicroCeph:  "19.2.0",
				types.MicroOVN:   "26.03",
			},
			errContains: `invalid MicroCeph version`,
		},
		{
			desc:    "Initiator MicroCeph version lookup error",
			handler: initiatorServices(errors.New("socket unavailable")),
			intentServices: map[types.ServiceType]string{
				types.MicroCloud: "3.4.0",
				types.LXD:        "6.10",
				types.MicroCeph:  "20.2.1",
				types.MicroOVN:   "26.03",
			},
			errContains: "socket unavailable",
		},
	}

	for _, tc := range cases {
		t.Run(tc.desc, func(t *testing.T) {
			t.Parallel()

			intent := types.SessionJoinPost{
				Name:     "node-2",
				Services: tc.intentServices,
			}

			err := validateIntent(context.Background(), tc.handler, intent)
			if tc.errContains == "" {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)
			require.ErrorContains(t, err, tc.errContains)
		})
	}
}
