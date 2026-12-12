package evidence

import "os/user"

// accountID returns the id homes.Home.UID carries (the uid on Unix, the SID on
// Windows) for a process owner's name, or "" when it can't be resolved. Names
// are not compared: MACHINE\alice and CORP\alice are different accounts.
var accountID = func(name string) string {
	if name == "" {
		return ""
	}
	u, err := user.Lookup(name)
	if err != nil {
		return ""
	}
	return u.Uid
}
