//go:build !windows

package windowsmdm

func Enroll(args EnrollmentArgs) error {
	return nil
}

func Unenroll(args EnrollmentArgs) error {
	return nil
}

func IsWindowsServer() (bool, error) {
	return false, nil
}

func TriggerSync() error {
	return nil
}

func HasActiveFleetEnrollment() bool {
	return false
}

func BindFleetEnrollmentToSystem() (string, error) {
	return "", nil
}

func SettleInterruptedAttempt(string) (pending bool, err error) {
	return false, nil
}
