package separator

// PublishLocalBootstrapStatus reports the on-disk model and runtime state
// without probing the engine or downloading anything. The website preview has
// no separation engine, so its sample data ships installed markers instead.
func (s *Service) PublishLocalBootstrapStatus() {
	s.publishRuntimeStatus(s.CurrentRuntimeStatus())
	s.publishModelBootstrap(s.CurrentModelBootstrapStatus())
}
