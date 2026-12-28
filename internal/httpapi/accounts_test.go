package httpapi_test

import (
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func TestAccountLifecycle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	if err := data.BootstrapPlatform(t.Context(), "platform@example.test", demoPassword); err != nil {
		t.Fatal(err)
	}
	if err := data.BootstrapPlatform(t.Context(), "platform@example.test", "different-password"); err != nil {
		t.Fatal(err)
	}
	router := httpapi.New(data, nil, nil)
	anonymous := client{router: router}
	loginEmail := func(email string) (client, store.Actor) {
		t.Helper()
		result := decode[struct {
			Token string      `json:"token"`
			Actor store.Actor `json:"actor"`
		}](t, anonymous.send("POST", "/auth/login", "", map[string]string{"email": email, "password": demoPassword}), 200)
		return client{router: router, token: result.Token}, result.Actor
	}
	operator, platform := loginEmail("platform@example.test")
	if platform.Role != store.PlatformAdmin || platform.TenantID != 0 {
		t.Fatalf("unexpected platform account: %+v", platform)
	}
	expectStatus(t, operator.send("GET", "/orders", "", nil), http.StatusForbidden)

	signup := map[string]string{"shop_name": "Cedar Supply", "email": "OWNER@example.test", "password": demoPassword}
	registered := decode[store.Actor](t, anonymous.send("POST", "/auth/register", "", signup), 201)
	expectStatus(t, anonymous.send("POST", "/auth/register", "", signup), 409)
	owner, actor := loginEmail("owner@example.test")
	if actor.TenantID != registered.TenantID || actor.Role != store.TenantAdmin || actor.TenantName != "Cedar Supply" {
		t.Fatalf("login did not resolve the store: %+v", actor)
	}
	shops := decode[[]store.Shop](t, operator.send("GET", "/platform/shops?q=Cedar", "", nil), 200)
	if len(shops) != 1 || shops[0].Accounts != 1 {
		t.Fatalf("unexpected stores: %+v", shops)
	}
	expectStatus(t, owner.send("GET", "/platform/accounts", "", nil), 403)
	expectStatus(t, anonymous.send("POST", "/auth/register", "", map[string]string{
		"shop_name": "X", "email": "x@example.test", "password": demoPassword, "role": "staff",
	}), 400)

	issue := func() string {
		t.Helper()
		result := decode[struct{ Token string }](t, owner.send("POST", "/team/invitations", "",
			map[string]string{"email": "clerk@example.test", "name": "门店员工"}), 201)
		return result.Token
	}
	oldToken := issue()
	token := issue()
	expectStatus(t, anonymous.send("POST", "/auth/invitations/preview", "", map[string]string{"token": oldToken}), 404)
	preview := decode[store.Invitation](t, anonymous.send("POST", "/auth/invitations/preview", "", map[string]string{"token": token}), 200)
	if preview.Email != "clerk@example.test" || preview.TenantName != "Cedar Supply" || preview.Name != "门店员工" {
		t.Fatalf("unexpected invitation: %+v", preview)
	}

	body := map[string]string{"token": token, "password": demoPassword}
	employee := decode[store.Actor](t, anonymous.send("POST", "/auth/invitations/accept", "", body), 201)
	expectStatus(t, anonymous.send("POST", "/auth/invitations/accept", "", body), 404)
	staff, person := loginEmail("clerk@example.test")
	if person.Role != store.Staff || person.TenantID != actor.TenantID || person.UserID != employee.UserID {
		t.Fatalf("wrong employee identity: %+v", person)
	}
	expectStatus(t, staff.send("GET", "/team/accounts", "", nil), 403)
	expectStatus(t, staff.send("GET", "/orders", "", nil), 200)

	changeStaff := fmt.Sprintf("/team/accounts/%d", employee.UserID)
	harbor := login(t, router, "harbor", "admin")
	expectStatus(t, harbor.send("PATCH", changeStaff, "", map[string]bool{"enabled": false}), 404)
	expectStatus(t, owner.send("PATCH", changeStaff, "", map[string]bool{"enabled": false}), 204)
	expectStatus(t, staff.send("GET", "/auth/me", "", nil), 401)
	expectStatus(t, anonymous.send("POST", "/auth/login", "", map[string]string{"email": "clerk@example.test", "password": demoPassword}), 401)
	expectStatus(t, owner.send("PATCH", changeStaff, "", map[string]bool{"enabled": true}), 204)
	staff, _ = loginEmail("clerk@example.test")

	ownerPath := fmt.Sprintf("/platform/accounts/%d", actor.UserID)
	expectStatus(t, operator.send("PATCH", ownerPath, "", map[string]bool{"enabled": false}), 409)
	shopPath := fmt.Sprintf("/platform/shops/%d", actor.TenantID)
	expectStatus(t, operator.send("PATCH", shopPath, "", map[string]bool{"enabled": false}), 204)
	expectStatus(t, staff.send("GET", "/orders", "", nil), 401)
	expectStatus(t, owner.send("GET", "/team/accounts", "", nil), 401)
	expectStatus(t, operator.send("PATCH", shopPath, "", map[string]bool{"enabled": true}), 204)
	expectStatus(t, staff.send("GET", "/auth/me", "", nil), 401)
	restored, _ := loginEmail("owner@example.test")
	expectStatus(t, restored.send("POST", "/auth/logout", "", nil), 204)
	expectStatus(t, restored.send("GET", "/auth/me", "", nil), 401)
	audit := decode[[]store.AccountAudit](t, operator.send("GET", "/platform/audit", "", nil), 200)
	if len(audit) < 8 || audit[0].Action != "shop_enabled" {
		t.Fatalf("unexpected audit: %+v", audit)
	}
}

func TestLoginRateLimit(t *testing.T) {
	endpoint := os.Getenv("TRADEPILOT_TEST_REDIS_URL")
	if endpoint == "" {
		t.Skip("set TRADEPILOT_TEST_REDIS_URL")
	}
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	opts, err := redis.ParseURL(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	redisClient := redis.NewClient(opts)
	t.Cleanup(func() { redisClient.Close() })
	requester := client{router: httpapi.New(data, nil, redisClient)}
	body := map[string]string{
		"email": fmt.Sprintf("limited-%d@example.test", time.Now().UnixNano()), "password": demoPassword,
	}
	for i := 0; i < 12; i++ {
		expectStatus(t, requester.send("POST", "/auth/login", "", body), 401)
	}
	rejected := requester.send("POST", "/auth/login", "", body)
	expectStatus(t, rejected, http.StatusTooManyRequests)
	if rejected.Header().Get("Retry-After") == "" {
		t.Fatal("missing retry window")
	}
}
