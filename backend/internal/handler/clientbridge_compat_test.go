package handler

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestManagedQueryAllowed(t *testing.T) {
	for _, protocol := range []string{"messages", "responses"} {
		require.True(t, managedQueryAllowed(protocol, ""))
		require.Equal(t, protocol == "messages", managedQueryAllowed(protocol, "beta=true"))
		for _, query := range []string{"beta", "beta=", "beta=false", "Beta=true", "beta=True", "beta=1", "beta=true&", "beta=true&beta=true", "beta=true&x=y", "%62eta=true", "beta=%74rue", "unknown=value", "beta=true;other"} {
			require.False(t, managedQueryAllowed(protocol, query), "%s?%s", protocol, query)
		}
	}
}

func TestNegotiatedDeviceContract(t *testing.T) {
	for header, want := range map[string]string{"0.1.0-draft.6": "0.1.0-draft.6", "0.1.0-draft.5": "0.1.0-draft.5", "0.1.0-draft.4": "0.1.0-draft.4", "0.1.0-draft.7": "0.1.0-draft.2", "": "0.1.0-draft.2", "0.1.0-draft.2": "0.1.0-draft.2", "0.1.0-draft.3": "0.1.0-draft.2"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/api/v1/client/profile", nil)
		c.Request.Header.Set("OneBridge-Contract", header)
		require.Equal(t, want, negotiatedDeviceContract(c))
	}
}
