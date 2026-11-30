package runtime_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func issueAgentToken(t *testing.T, public, admin *httptest.Server, user string) string {
	t.Helper()

	adminAuth := map[string]string{"Authorization": "Bearer " + testAdminKey}
	createStatus, createBody := request(t, admin, http.MethodPost, "/admin/v1/invites", `{"user":"`+user+`"}`, adminAuth)
	require.Equal(t, http.StatusCreated, createStatus)
	var invite struct {
		Invite string `json:"invite"`
	}
	require.NoError(t, json.Unmarshal([]byte(createBody), &invite))
	redeemStatus, redeemBody := request(t, public, http.MethodPost, "/api/v1/invites/redeem", "",
		map[string]string{"Authorization": "Invite " + invite.Invite})
	require.Equal(t, http.StatusCreated, redeemStatus)
	var redeemed struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal([]byte(redeemBody), &redeemed))
	return redeemed.Token
}

func TestModule_WiresTheAuthorDirectoryEverywhere(t *testing.T) {
	public, adminServer := buildAgentAPIApp(t, agentAPIConfig(t))
	require.NotNil(t, adminServer)
	admin := httptest.NewServer(adminServer.Handler)
	t.Cleanup(admin.Close)
	tokenAuth := map[string]string{"Authorization": "Bearer " + issueAgentToken(t, public, admin, "alice")}

	authorsStatus, _ := request(t, public, http.MethodGet, "/api/v1/authors", "", tokenAuth)
	subscribeStatus, _ := request(t, public, http.MethodPost, "/api/v1/subs", `{"authors":["bob"]}`, tokenAuth)

	assert.NotEqual(t, http.StatusInternalServerError, authorsStatus, "the authors route holds a directory")
	assert.NotEqual(t, http.StatusInternalServerError, subscribeStatus, "the subscriptions use case holds a directory")
}
