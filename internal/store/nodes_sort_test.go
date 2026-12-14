package store

import (
	"context"
	"encoding/json"
	"testing"

	"ctlvps/internal/domain"
)

func TestNodeSortOrderNoCrossSourceCollision(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()

	// 1. 连续创建手动节点，应自动获得严格递增且大于 0 的 sort_order
	m1 := domain.Node{Name: "Manual-1", Protocol: domain.ProtocolShadowsocks, Server: "198.51.100.1", Port: 8388, Params: json.RawMessage(`{}`), Source: domain.NodeManual, Enabled: true}
	m2 := domain.Node{Name: "Manual-2", Protocol: domain.ProtocolShadowsocks, Server: "198.51.100.2", Port: 8388, Params: json.RawMessage(`{}`), Source: domain.NodeManual, Enabled: true}
	if err := s.CreateNode(ctx, &m1); err != nil {
		t.Fatalf("create m1: %v", err)
	}
	if err := s.CreateNode(ctx, &m2); err != nil {
		t.Fatalf("create m2: %v", err)
	}
	if m1.SortOrder <= 0 || m2.SortOrder <= m1.SortOrder {
		t.Fatalf("want strictly increasing >0 sort_order, got m1=%d m2=%d", m1.SortOrder, m2.SortOrder)
	}

	// 2. 同步两份不同的外部订阅，两者 sort_order 必须连续分块、不得互相穿插撞号
	extA := domain.ExternalSubscription{Name: "机场A", URL: "https://a.example.test/sub", Enabled: true}
	extB := domain.ExternalSubscription{Name: "机场B", URL: "https://b.example.test/sub", Enabled: true}
	if err := s.CreateExternal(ctx, &extA); err != nil {
		t.Fatalf("create extA: %v", err)
	}
	if err := s.CreateExternal(ctx, &extB); err != nil {
		t.Fatalf("create extB: %v", err)
	}
	_, _, _, err := s.ReplaceExternalNodes(ctx, extA.ID, []domain.Node{
		{Name: "A-1", Protocol: domain.ProtocolVLESS, Server: "198.51.100.11", Port: 443, Params: json.RawMessage(`{}`)},
		{Name: "A-2", Protocol: domain.ProtocolVLESS, Server: "198.51.100.12", Port: 443, Params: json.RawMessage(`{}`)},
	})
	if err != nil {
		t.Fatalf("sync extA: %v", err)
	}
	_, _, _, err = s.ReplaceExternalNodes(ctx, extB.ID, []domain.Node{
		{Name: "B-1", Protocol: domain.ProtocolHysteria2, Server: "198.51.100.21", Port: 443, Params: json.RawMessage(`{}`)},
		{Name: "B-2", Protocol: domain.ProtocolHysteria2, Server: "198.51.100.22", Port: 443, Params: json.RawMessage(`{}`)},
	})
	if err != nil {
		t.Fatalf("sync extB: %v", err)
	}

	list, err := s.ListNodes(ctx, NodeFilter{})
	if err != nil {
		t.Fatalf("list nodes: %v", err)
	}
	gotNames := make([]string, len(list))
	for i, n := range list {
		gotNames[i] = n.Name
	}
	wantNames := []string{"Manual-1", "Manual-2", "A-1", "A-2", "B-1", "B-2"}
	for i, want := range wantNames {
		if gotNames[i] != want {
			t.Fatalf("order mismatch at %d: got %v, want %v", i, gotNames, wantNames)
		}
	}

	// 3. 在子分类（仅手动节点）中对调顺序，只复用手动节点的槽位，不与外部订阅穿插
	if err := s.ReorderNodes(ctx, []int64{m2.ID, m1.ID}); err != nil {
		t.Fatalf("reorder manual subset: %v", err)
	}
	list2, err := s.ListNodes(ctx, NodeFilter{})
	if err != nil {
		t.Fatalf("list nodes after reorder: %v", err)
	}
	gotNames2 := make([]string, len(list2))
	for i, n := range list2 {
		gotNames2[i] = n.Name
	}
	wantNames2 := []string{"Manual-2", "Manual-1", "A-1", "A-2", "B-1", "B-2"}
	for i, want := range wantNames2 {
		if gotNames2[i] != want {
			t.Fatalf("subset reorder polluted other sources: got %v, want %v", gotNames2, wantNames2)
		}
	}
}
