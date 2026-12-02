package launcher

// The Unix /dev glob patterns do not enumerate Windows COM ports.
func serialDevices(string) ([]string, error) { return nil, nil }
