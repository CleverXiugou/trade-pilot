package httpapi_test

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
)

func TestShopProfileAndEmployeeManagement(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := testStore(t)
	router := httpapi.New(data, nil, nil)
	admin := login(t, router, "orchard", "admin")
	staff := login(t, router, "orchard", "staff")
	other := login(t, router, "harbor", "admin")
	anonymous := client{router: router}

	profile := store.ShopProfile{Name: "果园新店", ContactPhone: "021-55550123", Address: "上海市中山北路"}
	fields := map[string]string{"name": profile.Name, "contact_phone": profile.ContactPhone, "address": profile.Address}
	expectStatus(t, staff.send("PUT", "/shop/profile", "", fields), 403)
	updated := decode[store.ShopProfile](t, admin.send("PUT", "/shop/profile", "", fields), 200)
	profile.ID = updated.ID
	if updated != profile {
		t.Fatalf("unexpected shop profile: %+v", updated)
	}
	if got := decode[store.ShopProfile](t, admin.send("GET", "/shop/profile", "", nil), 200); got != profile {
		t.Fatalf("profile changes were not persisted: %+v", got)
	}
	if got := decode[store.Actor](t, staff.send("GET", "/auth/me", "", nil), 200); got.TenantName != profile.Name {
		t.Fatalf("existing employee session did not resolve the new store name: %+v", got)
	}
	if got := decode[store.ShopProfile](t, other.send("GET", "/shop/profile", "", nil), 200); got.Name != "港湾商家" || got.ContactPhone != "" {
		t.Fatalf("other tenant was modified: %+v", got)
	}

	const email = "new-employee@example.test"
	issue := func(name string) string {
		t.Helper()
		result := decode[struct{ Token string }](t, admin.send("POST", "/team/invitations", "", map[string]string{
			"email": email, "name": name,
		}), 201)
		return result.Token
	}
	accept := func(token string) store.Actor {
		t.Helper()
		return decode[store.Actor](t, anonymous.send("POST", "/auth/invitations/accept", "", map[string]string{
			"token": token, "password": demoPassword,
		}), 201)
	}
	search := func(c client, term string) []store.Account {
		t.Helper()
		return decode[[]store.Account](t, c.send("GET", "/team/accounts?q="+url.QueryEscape(term), "", nil), 200)
	}

	first := accept(issue("王晓玲"))
	if got := search(admin, "晓玲"); len(got) != 1 || got[0].Name != "王晓玲" || got[0].ID != first.UserID {
		t.Fatalf("partial name search did not find the employee: %+v", got)
	}
	path := fmt.Sprintf("/team/accounts/%d", first.UserID)
	expectStatus(t, other.send("PATCH", path+"/name", "", map[string]string{"name": "越店修改"}), 404)
	expectStatus(t, admin.send("PATCH", path+"/name", "", map[string]string{"name": "王晓宁"}), 204)
	if got := search(admin, email); len(got) != 1 || got[0].Name != "王晓宁" {
		t.Fatalf("email search lost the updated name: %+v", got)
	}
	if got := search(other, "晓宁"); len(got) != 0 {
		t.Fatalf("name search leaked an employee from another shop: %+v", got)
	}

	expectStatus(t, staff.send("DELETE", path, "", nil), 403)
	expectStatus(t, other.send("DELETE", path, "", nil), 404)
	expectStatus(t, admin.send("DELETE", path, "", nil), 409)
	expectStatus(t, admin.send("PATCH", path, "", map[string]bool{"enabled": false}), 204)
	expectStatus(t, admin.send("DELETE", path, "", nil), 204)
	expectStatus(t, admin.send("PATCH", path, "", map[string]bool{"enabled": true}), 404)
	if got := search(admin, email); len(got) != 0 {
		t.Fatalf("deleted employee remained in search results: %+v", got)
	}
	expectStatus(t, anonymous.send("POST", "/auth/login", "", map[string]string{"email": email, "password": demoPassword}), 401)
	audit := decode[[]store.AccountAudit](t, admin.send("GET", "/team/audit", "", nil), 200)
	if len(audit) == 0 || audit[0].Action != "employee_deleted" || audit[0].Target != email {
		t.Fatalf("missing deletion audit event: %+v", audit)
	}
	second := accept(issue("王晓宁"))
	if second.UserID == first.UserID {
		t.Fatal("re-invitation reused a deleted account")
	}
	if got := search(admin, email); len(got) != 1 || got[0].ID != second.UserID || !got[0].Enabled {
		t.Fatalf("re-invitation did not create an active account: %+v", got)
	}

	const legacyEmail = "legacy-invite@example.test"
	legacy := decode[struct{ Token string }](t, admin.send("POST", "/team/invitations", "", map[string]string{
		"email": legacyEmail, "name": "旧邀请",
	}), 201)
	if _, err := data.DB().ExecContext(t.Context(), `
        UPDATE employee_invitations SET display_name = '' WHERE tenant_id = $1 AND email = $2`, profile.ID, legacyEmail); err != nil {
		t.Fatal(err)
	}
	legacyRequest := map[string]string{"token": legacy.Token, "password": demoPassword}
	expectStatus(t, anonymous.send("POST", "/auth/invitations/accept", "", legacyRequest), 400)
	legacyRequest["name"] = "旧邀请员工"
	expectStatus(t, anonymous.send("POST", "/auth/invitations/accept", "", legacyRequest), 201)
	if got := search(admin, legacyEmail); len(got) != 1 || got[0].Name != "旧邀请员工" {
		t.Fatalf("legacy invitation did not record the employee name: %+v", got)
	}
}
