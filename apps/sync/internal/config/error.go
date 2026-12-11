package config

// Error contains only schema paths and controlled diagnostics, never configuration values.
type Error struct {
	Field   string
	Message string
}

func (e *Error) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

func invalid(field, message string) error {
	return &Error{Field: field, Message: message}
}

func requiredSecret(field, ref string) (string, error) {
	if ref == "" {
		return "", invalid(field, "required field is missing")
	}
	if !envName.MatchString(ref) {
		return "", invalid(field, "must name an environment variable")
	}
	value, ok := secret(ref)
	if !ok {
		// A syntactically valid reference may still be a mistakenly pasted credential.
		return "", invalid(field, "referenced environment variable is missing or empty")
	}
	return value, nil
}
