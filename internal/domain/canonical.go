package domain

import (
	"path"
	"regexp"
	"strings"
)

var transientIdentityToken = regexp.MustCompile(`^(?:0x[0-9a-f]+|\d+|[0-9a-f]{8,})$`)

// CanonicalEntityKey constructs the persisted identity used by every entity
// ingestion and resolution path.
func CanonicalEntityKey(kind, name, repository, file, version string) string {
	switch kind {
	case "repository":
		return RepositoryKey(name)
	case "file":
		return FileKey(repository, name)
	case "symbol":
		return SymbolKey(repository, file, name)
	case "dependency":
		return DependencyKey(name, version)
	case "error":
		return ErrorKey(name)
	default:
		return strings.ToLower(strings.TrimSpace(kind)) + ":" + NormalizeIdentity(name)
	}
}

func RepositoryKey(remote string) string {
	value := strings.ToLower(strings.TrimSpace(remote))
	value = strings.TrimPrefix(value, "repository:")
	value = strings.TrimSuffix(value, "/")
	value = strings.TrimSuffix(value, ".git")
	if index := strings.Index(value, "://"); index >= 0 {
		value = value[index+3:]
	}
	if at := strings.LastIndex(value, "@"); at >= 0 {
		value = value[at+1:]
	}
	value = strings.Replace(value, ":", "/", 1)
	return "repository:" + value
}

func FileKey(repository, file string) string {
	file = strings.TrimPrefix(strings.TrimSpace(file), "file:")
	repositoryPart := strings.TrimPrefix(RepositoryKey(repository), "repository:")
	if strings.HasPrefix(file, repositoryPart+":") {
		return "file:" + file
	}
	return "file:" + repositoryPart + ":" + path.Clean(strings.ReplaceAll(file, "\\", "/"))
}

func SymbolKey(repository, file, symbol string) string {
	symbol = strings.TrimPrefix(strings.TrimSpace(symbol), "symbol:")
	filePart := strings.TrimPrefix(FileKey(repository, file), "file:")
	if strings.HasPrefix(symbol, filePart+":") {
		return "symbol:" + symbol
	}
	return "symbol:" + filePart + ":" + symbol
}

func DependencyKey(name, version string) string {
	name = strings.TrimPrefix(strings.TrimSpace(name), "dependency:")
	if version == "" && strings.Contains(name, "@") {
		return "dependency:" + strings.ToLower(name)
	}
	return "dependency:" + strings.ToLower(strings.TrimSpace(name)) + "@" + strings.ToLower(strings.TrimSpace(version))
}

func ErrorKey(message string) string {
	message = strings.TrimPrefix(strings.TrimSpace(message), "error:")
	fields := strings.Fields(strings.ToLower(strings.TrimSpace(message)))
	for index, field := range fields {
		if transientIdentityToken.MatchString(field) {
			fields[index] = "#"
		}
	}
	return "error:" + strings.Join(fields, " ")
}

func NormalizeIdentity(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(value)), " "))
}
