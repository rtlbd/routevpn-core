package payments

// SetRenewalPage changes how many due customers RenewDue reads at once.
func (s *Service) SetRenewalPage(n int) { s.renewalPage = n }
