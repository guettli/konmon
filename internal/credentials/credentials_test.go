package credentials

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/guettli/konmon/internal/checks"
)

// A JWT with exp 2027-01-01.
const token = "eyJhbGciOiJSUzI1NiJ9.eyJleHAiOjE3OTg3NjE2MDB9.c2ln" //nolint:gosec // gitleaks:allow (a fake JWT, only its exp is read)

func TestCollector(t *testing.T) {
	client := fake.NewClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "tok", Namespace: "a"}, Data: map[string][]byte{"token": []byte(token)}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "db", Namespace: "a"}, Data: map[string][]byte{"password": []byte("hunter2")}},
	)
	var selectors []string
	client.PrependReactor("list", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
		selectors = append(selectors, a.(k8stesting.ListAction).GetListRestrictions().Fields.String())
		return false, nil, nil
	})
	c := &Collector{Client: client.CoreV1(), MaxAge: time.Hour}
	now := time.Now()
	if got, _ := c.Credentials(now); got != nil {
		t.Fatalf("before the first read: %+v", got)
	}
	if err := c.Update(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if len(selectors) != 1 || selectors[0] != skipped {
		t.Errorf("field selectors = %q", selectors)
	}
	got, complete := c.Credentials(now)
	if !complete || len(got) != 2 || got[checks.SecretKey{Namespace: "a", Name: "tok"}].Credentials[0].Token == nil ||
		len(got[checks.SecretKey{Namespace: "a", Name: "db"}].Credentials) != 0 {
		t.Fatalf("credentials = %+v, complete %v", got, complete)
	}

	// Listing fails: the last credentials stay, then go stale.
	client.PrependReactor("list", "secrets", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	if err := c.Update(context.Background(), now.Add(time.Minute)); err == nil {
		t.Fatal("no error")
	}
	got, complete = c.Credentials(now.Add(2 * time.Hour))
	if complete || len(got) != 2 || !got[checks.SecretKey{Namespace: "a", Name: "tok"}].Stale || c.Err() == nil {
		t.Errorf("after a failure: %+v, complete %v", got, complete)
	}
}

// Pages are followed, and Skip drops namespaces before the data is parsed.
func TestCollectorPagesAndSkip(t *testing.T) {
	client := fake.NewClientset()
	pages := map[string]*corev1.SecretList{
		"": {ListMeta: metav1.ListMeta{Continue: "p2"}, Items: []corev1.Secret{
			{ObjectMeta: metav1.ObjectMeta{Name: "one", Namespace: "a", ResourceVersion: "7"}, Data: map[string][]byte{"token": []byte(token)}},
		}},
		"p2": {Items: []corev1.Secret{
			{ObjectMeta: metav1.ObjectMeta{Name: "two", Namespace: "a"}, Data: map[string][]byte{"token": []byte(token)}},
			{ObjectMeta: metav1.ObjectMeta{Name: "three", Namespace: "kube-system"}, Data: map[string][]byte{"token": []byte(token)}},
		}},
	}
	client.PrependReactor("list", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
		cont := a.(k8stesting.ListActionImpl).ListOptions.Continue
		return true, pages[cont], nil
	})
	c := &Collector{Client: client.CoreV1(), MaxAge: time.Hour, Skip: func(ns string) bool { return ns == "kube-system" }}
	if err := c.Update(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	got, _ := c.Credentials(time.Now())
	if len(got) != 2 || got[checks.SecretKey{Namespace: "a", Name: "one"}].ResourceVersion != "7" {
		t.Errorf("credentials = %+v", got)
	}
}
