package workflow

// HasApproval reports whether the workflow can stop for a human before landing,
// including an approval nested inside a loop.
func HasApproval(nodes []Node) bool {
	for _, node := range nodes {
		if node.Type == NodeApproval {
			return true
		}
		if HasApproval(node.Nodes) {
			return true
		}
	}
	return false
}
