package db

func init() {
	register(cmdLeaderStart, handle(applyLeaderStart))
	register(cmdMigrate, handle(applyMigrate))
	register(cmdCreateCluster, handle(applyCreateCluster))
	register(cmdChangeKeys, handle(applyChangeKeys))
	register(cmdAddRootWrap, handle(applyAddRootWrap))
	register(cmdPruneTerms, handle(applyPruneTerms))
	register(cmdForgetUpgrades, handle(applyForgetUpgrades))
	register(cmdRegisterMember, handle(applyRegisterMember))
	register(cmdCreateJoinToken, handle(applyCreateJoinToken))
	register(cmdAdmitMember, handle(applyAdmitMember))
	register(cmdRemoveMember, handle(applyRemoveMember))
	register(cmdSetDisplayName, handle(applySetDisplayName))
	register(cmdDeleteExpiredJoinTokens, handle(applyDeleteExpiredJoinTokens))
	register(cmdSetDrainState, handle(applySetDrainState))
}
