package cyborgdb

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"testing"
)

// trainingStatusBody includes a field the contract does not document, which
// must not reach the caller.
const trainingStatusBody = `{
	"training_collections": ["a", "b"],
	"currently_training": "a",
	"queued_collections": ["b"],
	"worker_running": true,
	"worker_pid": 1234
}`

func TestGetTrainingStatusMapsFields(t *testing.T) {
	srv, rec := recordServer(t, 200, trainingStatusBody)
	client, err := NewClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	status, err := client.GetTrainingStatus(context.Background())
	if err != nil {
		t.Fatalf("GetTrainingStatus: %v", err)
	}
	want := &TrainingStatus{
		TrainingCollections: []string{"a", "b"},
		QueuedCollections:   []string{"b"},
		CurrentlyTraining:   "a",
		WorkerRunning:       true,
		TrainingIndexes:     []string{"a", "b"},
	}
	if !reflect.DeepEqual(status, want) {
		t.Errorf("status = %+v, want %+v", status, want)
	}
	if rec.Method != http.MethodGet || rec.Path != "/v1/collections/training-status" {
		t.Errorf("request = %s %s, want GET /v1/collections/training-status", rec.Method, rec.Path)
	}
}

// TestGetTrainingStatusLeavesOutServiceInternals: only the documented fields,
// plus the deprecated training_indexes, reach the caller.
func TestGetTrainingStatusLeavesOutServiceInternals(t *testing.T) {
	srv, _ := recordServer(t, 200, trainingStatusBody)
	client, err := NewClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	status, err := client.GetTrainingStatus(context.Background())
	if err != nil {
		t.Fatalf("GetTrainingStatus: %v", err)
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var keys map[string]interface{}
	_ = json.Unmarshal(raw, &keys)
	if got, want := sortedKeys(keys), []string{"currently_training", "queued_collections", "training_collections", "training_indexes", "worker_running"}; !reflect.DeepEqual(got, want) {
		t.Errorf("serialized keys = %v, want %v", got, want)
	}
}

func TestGetTrainingStatusEmptyIsNotNil(t *testing.T) {
	srv, _ := recordServer(t, 200, `{"training_collections": [], "queued_collections": [], "currently_training": null, "worker_running": false}`)
	client, err := NewClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	status, err := client.GetTrainingStatus(context.Background())
	if err != nil {
		t.Fatalf("GetTrainingStatus: %v", err)
	}
	for name, got := range map[string][]string{
		"TrainingCollections": status.TrainingCollections,
		"QueuedCollections":   status.QueuedCollections,
		"TrainingIndexes":     status.TrainingIndexes,
	} {
		if got == nil || len(got) != 0 {
			t.Errorf("%s = %v, want empty non-nil slice", name, got)
		}
	}
	if status.CurrentlyTraining != "" {
		t.Errorf("CurrentlyTraining = %q, want \"\"", status.CurrentlyTraining)
	}
}

func TestIsTrainingUsesTrainingStatus(t *testing.T) {
	srv, _ := recordServer(t, 200, trainingStatusBody)
	client, err := NewClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	for name, want := range map[string]bool{"a": true, "c": false} {
		collection := &Collection{collectionName: name, client: client.internal}
		got, err := collection.IsTraining(context.Background())
		if err != nil {
			t.Fatalf("IsTraining(%s): %v", name, err)
		}
		if got != want {
			t.Errorf("IsTraining(%s) = %v, want %v", name, got, want)
		}
	}
}

func TestGetTrainingStatusReturnsTypedError(t *testing.T) {
	srv, _ := recordServer(t, 500, `{"detail":"boom"}`)
	client, err := NewClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	_, err = client.GetTrainingStatus(context.Background())
	var service *ServiceError
	if !errors.As(err, &service) {
		t.Fatalf("GetTrainingStatus on 500 returned %T, want *ServiceError", err)
	}
}
