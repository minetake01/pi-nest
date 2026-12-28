package domain

// NodeStatus is what a node says of itself to the Hub and to the GUIs.
type NodeStatus struct {
	NodeID   string        `json:"node_id"`
	HostOS   string        `json:"host_os"`
	Projects []NodeProject `json:"projects"`
	// Addresses are where a GUI can try to reach the node directly.
	Addresses []string `json:"addresses"`
	// Run names the node's current run, which every instruction is for.
	Run string `json:"run"`
}

// NodeProject is where a project lives on a node.
type NodeProject struct {
	ProjectID string  `json:"project_id"`
	LocalPath *string `json:"local_path"`
}

// ListedNode is a node in a list.
type ListedNode struct {
	NodeStatus
	Online bool `json:"online"`
}
