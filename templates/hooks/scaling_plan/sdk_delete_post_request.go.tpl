if err == nil {
	return nil, ackrequeue.NeededAfter(errors.New("scaling plan deletion in progress"), 15*time.Second)
}
