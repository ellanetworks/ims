package sipcapture

const (
	RolePCSCF = "pcscf"
	RoleICSCF = "icscf"
	RoleSCSCF = "scscf"
	RoleIBCF  = "ibcf"
)

var Roles = []string{RolePCSCF, RoleICSCF, RoleSCSCF, RoleIBCF}

// TS 23.228 clause 3.2
func Interface(role string) string {
	if role == RolePCSCF {
		return "Gm"
	}

	return ""
}
