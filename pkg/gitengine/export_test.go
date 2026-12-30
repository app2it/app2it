package gitengine

// SetMaxFileBytes changes the largest file a push may have.
func (m *Manager) SetMaxFileBytes(n int64) { m.maxFileBytes = n }
