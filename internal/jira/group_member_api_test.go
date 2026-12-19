package jira

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

func newGroupMemberTestClient(t *testing.T, f *FakeJiraUsers) *atlassian.Client {
	t.Helper()
	client, err := atlassian.NewClient(atlassian.ClientConfig{URL: f.URL(), User: "test@example.com", Token: "token"})
	if err != nil {
		t.Fatalf("creating client: %s", err)
	}
	return client
}

func TestListGroupMembers_pagesAndKeepsDeactivatedUsers(t *testing.T) {
	var users []FakeUser
	var ids []string
	for i := range 120 {
		id := fmt.Sprintf("acc-%03d", i)
		users = append(users, FakeUser{AccountID: id, DisplayName: "User " + id, Inactive: i%7 == 0})
		ids = append(ids, id)
	}
	f := NewFakeJiraUsers(t, users...)
	f.AddGroup("g1", ids...)
	client := newGroupMemberTestClient(t, f)

	members, status, err := listGroupMembers(context.Background(), client, "g1")
	if err != nil || status != http.StatusOK {
		t.Fatalf("listGroupMembers: status %d, err %v", status, err)
	}
	if !slices.Equal(members, ids) {
		t.Fatalf("got %d members, want all %d, deactivated ones included", len(members), len(ids))
	}
}

func TestListGroupMembers_groupNotFound(t *testing.T) {
	f := NewFakeJiraUsers(t)
	client := newGroupMemberTestClient(t, f)

	members, status, err := listGroupMembers(context.Background(), client, "gone")
	if err != nil || status != http.StatusNotFound || members != nil {
		t.Fatalf("got members %v, status %d, err %v; want nil, 404, nil", members, status, err)
	}
}

func TestAddGroupMember(t *testing.T) {
	ctx := context.Background()
	users := []FakeUser{{AccountID: "u1"}, {AccountID: "u2"}}

	t.Run("adds", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1", "u2")
		if err := addGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "u1"); err != nil {
			t.Fatalf("addGroupMember: %s", err)
		}
		if got, _ := f.Members("g1"); !slices.Equal(got, []string{"u1", "u2"}) {
			t.Fatalf("members %v, want [u1 u2]", got)
		}
	})

	t.Run("already a member", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1", "u1")
		if err := addGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "u1"); err != nil {
			t.Fatalf("addGroupMember of a member: %s", err)
		}
		if got := f.Writes(); len(got) != 0 {
			t.Fatalf("writes %v, want none", got)
		}
	})

	t.Run("group not visible yet", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1")
		f.HideGroup("g1", 3)
		if err := addGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "u1"); err != nil {
			t.Fatalf("addGroupMember to a group created a moment ago: %s", err)
		}
		if got, _ := f.Members("g1"); !slices.Equal(got, []string{"u1"}) {
			t.Fatalf("members %v, want [u1]", got)
		}
	})

	t.Run("unknown user", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1")
		err := addGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "nobody")
		if err == nil || !strings.Contains(err.Error(), "adding user nobody to group g1") || !strings.Contains(err.Error(), "404") {
			t.Fatalf("got %v, want the 404 of the add", err)
		}
	})

	t.Run("group not found", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		err := addGroupMember(ctx, newGroupMemberTestClient(t, f), "gone", "u1")
		if err == nil || !strings.Contains(err.Error(), "no group with this ID exists") {
			t.Fatalf("got %v, want the missing group", err)
		}
		if got := f.Writes(); len(got) != 0 {
			t.Fatalf("writes %v, want none", got)
		}
	})

	t.Run("refused", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1")
		f.RefuseWrites("g1")
		err := addGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "u1")
		if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "identity provider") {
			t.Fatalf("got %v, want Jira's 403 with its message", err)
		}
	})
}

// postGroupMember counts a refused add as done when the user is a member: Jira
// can apply an add, fail, and refuse the add sent again.
func TestPostGroupMember_refusedButMember(t *testing.T) {
	f := NewFakeJiraUsers(t, FakeUser{AccountID: "u1"})
	f.AddGroup("g1", "u1")
	if err := postGroupMember(context.Background(), newGroupMemberTestClient(t, f), "g1", "u1"); err != nil {
		t.Fatalf("postGroupMember of a member: %s", err)
	}
	if got := f.Writes(); !slices.Equal(got, []string{"POST g1 u1"}) {
		t.Fatalf("writes %v, want the refused add", got)
	}
}

func TestRemoveGroupMember(t *testing.T) {
	ctx := context.Background()
	users := []FakeUser{{AccountID: "u1"}, {AccountID: "u2"}}

	t.Run("removes", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1", "u1", "u2")
		if err := removeGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "u1"); err != nil {
			t.Fatalf("removeGroupMember: %s", err)
		}
		if got, _ := f.Members("g1"); !slices.Equal(got, []string{"u2"}) {
			t.Fatalf("members %v, want [u2]", got)
		}
	})

	t.Run("not a member", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1", "u2")
		if err := removeGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "u1"); err != nil {
			t.Fatalf("removeGroupMember of a non-member: %s", err)
		}
	})

	t.Run("group gone", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		if err := removeGroupMember(ctx, newGroupMemberTestClient(t, f), "gone", "u1"); err != nil {
			t.Fatalf("removeGroupMember from a deleted group: %s", err)
		}
	})

	t.Run("user gone", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1", "u2")
		if err := removeGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "deleted-user"); err != nil {
			t.Fatalf("removeGroupMember of a deleted user: %s", err)
		}
	})

	t.Run("refused while a member", func(t *testing.T) {
		f := NewFakeJiraUsers(t, users...)
		f.AddGroup("g1", "u1")
		f.RefuseWrites("g1")
		err := removeGroupMember(ctx, newGroupMemberTestClient(t, f), "g1", "u1")
		if err == nil || !strings.Contains(err.Error(), "removing user u1 from group g1") || !strings.Contains(err.Error(), "403") {
			t.Fatalf("got %v, want Jira's 403", err)
		}
		if got, _ := f.Members("g1"); !slices.Equal(got, []string{"u1"}) {
			t.Fatalf("members %v, want [u1]", got)
		}
	})
}
