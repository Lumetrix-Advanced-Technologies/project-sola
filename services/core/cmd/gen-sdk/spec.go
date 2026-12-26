package main

// spec lists, per SDK module (packages/sdk/src/modules/<module>.ts), the Go types its generated file declares, one
// line per package below internal/: `<package>: <name> …`, a name being the Go type's (the TS type is named the same)
// or `<TS name>=<Go name>`. An `in` line lists request bodies (render.go: every member optional unless its `ts` tag says
// "!"). A Go type listed by two modules under one name is declared by the first and re-exported by the other; a named
// type of a struct the spec does not list is written out where it is used. Types only TypeScript knows (query
// parameters, template literals, the looser views a module keeps on purpose) stay in the module, written by hand.
var spec = []module{
	{"billing", `
		modules/billing: PayProvider Issuer TaxParty InvoiceTax CreditNote TaxProfile CollectionNotice Banner
		modules/billing: InvoiceLine Invoice Notification NextInvoice SubscriptionItem=Item
		modules/billing: CatalogModule=CatalogModuleView CatalogBundle=BundleView Catalog=CatalogView Tier=TierView
		modules/billing: Product=ProductView TierHeld ActionUsage TokensView TokenUsage=TokenUsageView
		modules/billing: TokenLedgerRow=LedgerEntry TokenStatement PackCheckoutResult PackRefundResult TierQuoteDetail
		modules/billing: QuoteLine Quote=TaxedQuote ModuleChange UsageItem ModulesResult TokenPack=PackView
		modules/billing: TierBundle=TierBundleView TokenAction=TokenActionView TokenUnit=TokenUnitView
		modules/billing: Subscription=SubscriptionView TokenBucket=Bucket BillingRefund=PaymentRefund NextAction
		modules/billing: CardContingency=CardContingencyView PlanCardPrice CheckoutResult PayResult DunningEvent
		modules/billing: BannerState BillingInterval BucketSource BusinessStatus InvoiceStatus
		modules/billing: ItemStatus ModuleChangeKind ModuleKind Severity TaxStatus TierKind UsageState
		contracts: Entitlements TokenBalance TokenMode
		integrations/payment: ProviderMode
		platform/countrypack: BillingRail
		in modules/billing: ModulesInput PublicQuoteInput
	`},
	{"books", `
		modules/books: Company Account Journal EntryLine=Line JournalEntry=Entry PostingRejection=Rejection Tax
		modules/books: InvoiceKind WorkspaceTaxView=TaxRegimeView TaxDocument FiscalPeriod LockResult FxRate=FXRate
		modules/books: InvoiceLine Allocation Invoice Payment StatementLine BankStatement=Statement MatchRun
		modules/books: ImportResult MatchCandidate TrialBalanceRow=TBRow TrialBalance ReportLine ReportSection
		modules/books: ProfitAndLoss BalanceSheet GeneralLedgerLine=GLLine GeneralLedger AgedItem AgedPartner
		modules/books: AgedReport VatRow=VATRow VatSummary=VATSummary BooksSummary=Summary IntegrityAnomaly=Anomaly
		modules/books: IntegrityReport AccountType AgeBucket=AgedBucket InvoiceState
		modules/books: JournalType PaymentDirection
		platform/taxpack: TaxProvenance=Provenance
		in modules/books: CompanyTaxPatch AccountInput AccountPatch ManualEntryLine ManualEntryInput ReverseInput
		in modules/books: TaxInput TaxPatch FxRateInput=FXRateInput InvoiceLineInput InvoiceInput PaymentInput
		in modules/books: StatementLineInput StatementImportInput=StatementImport ReconcileInput
	`},
	{"checkout", `
		contracts: CartLine PublicMerchant
		modules/checkout: District Division PublicLinkMeta PublicIdentity PublicPolicyRef PolicyVersion PublicSite
		modules/checkout: PublicPolicy PublicVariant PublicLine PublicTotals PublicDelivery PublicAddressForm
		modules/checkout: PublicShipping PublicProblem PaymentOption PublicPayment PublicOnlinePayment PublicPrefill
		modules/checkout: PublicRules SubmittedInfo PublicAdvance NextAction PublicOrderLine PublicOrderTotals
		modules/checkout: Tracking PublicStatus PublicLink SubmitResult PublicQuote LinkSource CheckoutLink=LinkView
		modules/checkout: CheckoutSubmission=Submission CheckoutConsent=Consent CreatedLink Funnel FunnelRates=Rates
		modules/checkout: CheckoutStats=Stats CheckoutSettings=Settings ShopDetails FunnelRow=funnelRow ShopPolicy
		modules/checkout: ShopChecklistItem=ChecklistItem ShopView PolicyTemplates CheckoutMeta=Meta CustomerStage
		modules/checkout: LinkKind LinkPurpose PolicyKind SubmissionOutcome
		platform/addressform: CountryRules=Rules AddressRegion=Region
		in modules/checkout: SubmitRequest RequestLine=reqLine CreateLinkInput=CreateLinkRequest PublishPolicyInput
	`},
	{"closer", `
		contracts: Address QuickReplyButton=QuickReply
		modules/closer: CartLine Candidate MessagePreview Conversation Attachment Message
		modules/closer: ConversationContext=ConvContext AgentState ChannelAccount Overview QuickReply Audience
		modules/closer: Broadcast Recipient TurnResult TrainingConsent=TrainingConsentView AudienceKind
		modules/closer: BroadcastStatus ChannelAccountStatus ConversationSource ConversationStage ConversationStatus
		modules/closer: MessageDirection MessageStatus
		integrations/brain: Intent
		in modules/closer: SendMessageInput=SendInput QuickReplyInput BroadcastInput ConnectAccountInput=ConnectInput
		in modules/closer: SandboxInput
	`},
	{"connect", `
		integrations/commerce: Capability PlatformSettingSpec=SettingSpec ListingIssue SourcingOffer AuthKind Platform
		modules/connect: PlatformView SyncToggles ConnectionSettings=ConnSettings CredentialView Health Connection
		modules/connect: PrivacyReview StartResult PendingConsent PendingVerification ConsentResult LocationsResult
		modules/connect: Link ChannelListing SyncRun OrderLink Alert Payout PayoutLine ClearingView SourcingOrder
		modules/connect: LastUnitDecision SafetyBuffer SettlementImport ReconciliationItem
		modules/connect: ChannelHeldLocation=ChannelLocation ChannelLocation=LocationView AssistRequest PrivacyRequest
		modules/connect: ChannelStockLine ChannelStockCorrection WebhookRow CatalogSource ConnectionStatus LinkStatus
		contracts: IntegrationMode
		in modules/connect: SettingsPatch ConnectApiKey=APIKeyInput StartConnect=StartInput ReconnectInput LinkPatch
		in modules/connect: SettleClearing=SettleInput
	`},
	{"connectMeta", `
		contracts: MetaStart MetaLogin MetaAsset MetaCAPIStatus MetaConnectStatus MetaFacebookComplete
		contracts: MetaWhatsAppComplete MetaSimulatedResult MetaKind MetaMode=IntegrationMode
		in contracts: MetaSimulatedInbound MetaDisconnect=MetaDisconnectInput
	`},
	{"crm", `
		modules/crm: Lifecycle DealStatus ActivityType TaskScope ContactAddress ContactStats=Stats ContactRisk=Risk
		modules/crm: Contact ContactBrief TagCount MergeResult ContactOrder=OrderSummary TimelineItem Stage Pipeline
		modules/crm: DealSource Deal BoardColumn Board Activity SegmentRules Segment SegmentPreview CrmSummary=Summary
		modules/crm: ChannelIdentity=Identity ContactKind=Kind
		contracts: ChannelProfile=Profile
		in modules/crm: ContactInput ContactPatch StageInput PipelineInput DealInput DealPatch MoveDealInput=MoveInput
		in modules/crm: ActivityInput ActivityPatch SegmentInput SegmentPatch
		in contracts: UpsertContactInput
	`},
	{"developer", `
		modules/identity: ScopedApiKey=APIKeyView ApiKeyScope
		modules/connect: WebhookEndpoint EndpointWithSecret WebhookDelivery McpConfirmation=MCPConfirmation
		modules/connect: ListingDraft ListingJobError ListingJob DeliveryStatus DraftStatus ListingJobStatus
		integrations/brain: ListingLimits=Limits
		in modules/identity: CreateScopedKey=CreateKeyInput
		in modules/connect: EndpointInput GenerateDrafts=GenerateInput DraftPatch
	`},
	{"edu", `
		contracts: QuizOption=AcademyQuizOption AcademyCourse AcademyLesson AcademyQuizQuestion AcademyLessonStats
		contracts: AcademyStats AcademyStarterResult ContentSource ContentStatus
		modules/edu: Course LessonSummary QuizQuestion Progress QuestionResult QuizResult CompleteResult Streak
		modules/edu: LearnerSettings MemberProgress TeamProgress Summary Tips
		in contracts: AcademyCourseInput AcademyLessonInput
	`},
	{"identity", `
		modules/identity: User=UserView Member TenantMembership=TenantView CountryPackSummary=PackSummary
		modules/identity: MeModule=ModuleView MfaStatus=MFAStatus CountryOption SignupInfo TermsView OwnerTwoStepView
		modules/identity: TotpSetup=TOTPSetup Accepted VerifiedEmail Me InviteResult CreatedApiKey=CreatedKey
		modules/identity: ConsentScope=ScopeChoice ConsentResult Company RoleInfo=RoleView ApiKey=APIKeyView
		modules/identity: ConsentRequest AuditEvent AuditActor
		contracts: CompanyAddress=Address
		in modules/identity: MfaLoginInput=MFAInput WaitlistInput AcceptTermsInput ChangePasswordInput EmailInput
		in modules/identity: VerifyEmailInput ResetPasswordInput LoginInput SignupInput SwitchTenantInput=SwitchInput
		in modules/identity: InviteUserInput=InviteInput UpdateUserInput=MemberPatch ConsentDecision
	`},
	{"live", `
		modules/live: LiveFeatured=Featured LiveSessionCounts=SessionCounts LiveSession=Session LiveParsed=Parsed
		modules/live: LiveComment=Comment LiveClaim=Claim LiveProductStat=ProductStat LiveStats=Stats
		modules/live: LiveOverview=Overview LiveProcessResult=ProcessResult LiveEndResult=EndResult
		modules/live: LiveReplayResult=ReplayResult LiveFeed=Feed LiveClaimStatus LiveCommentAction LiveIntent
		modules/live: LivePlatform LiveReplyStatus LiveSessionStatus
		in modules/live: LiveFeaturedInput=FeaturedInput LiveSessionInput=SessionInput LiveSessionPatch=SessionPatch
		in modules/live: LiveSimulateInput=SimulateInput LiveManualClaimInput=ManualClaimInput
	`},
	{"notify", `
		modules/notify: NotificationPreferences=PreferencesView PhoneVerificationStarted=PhoneStart ClientError
		modules/notify: FeedbackCluster FeedbackTeam=Team NotifyCategory
		contracts: FeedbackUpdate
		in modules/notify: PreferencesPatch FeedbackClusterUpdate=ClusterUpdate FeedbackInput
	`},
	{"ops", `
		platform/module: Permission SettingsSpec FlagSpec ActionSpec Manifest Health Capabilities Tier
		platform/tenancy: Enablement=ModuleCount OpsTenant=Tenant
		modules/ops: KillSwitch=KillSwitchView LayerMeta=layerMeta ModuleSummary Migration ModuleEventStats ActionRun
		modules/ops: ModuleMetrics SecretField SettingsView FlagOverride ActionResult ReleaseResult TenantModule
		modules/ops: TenantUsage OwnerResult CreatedTenant SetModuleResult ReplayResult EventRecord Incident
		modules/ops: KbEntry=KBEntry KbDocument=KBDocument KbHit=KBHit MaintenanceView SystemStatus=SystemView
		modules/ops: TrainingManifest TrainingExport AIDeployment MetricsSummary PlatformCredentialVariable
		modules/ops: PlatformCredentialProvider PlatformCredentialsView IntegrationModes ModuleHealthRow Overview
		modules/ops: BillingOverview ContingencyPanel ContingencySwitch ContingencyEngaged ContingencyCounsel
		modules/ops: MaskedSecret ProviderStatus IntegrationsView ContingencySide ContingencySwitchKind
		platform/ports: PortInfo=Info
		platform/events: ConsumerInfo OutboxError DeadLetter
		platform/jobs: JobKind=KindInfo Job JobKindStats=KindStats JobStats=Stats
		platform/telemetry: MetricSample=Sample
		modules/connect: OpsConnectConnectionRow=OpsConnectionRow OpsReconciliationRow=OpsReconRow OpsDismissRequest
		platform/flags: FlagState=State
		platform/audit: AuditEntry=Record
		platform/incidents: IncidentTimelineEntry=TimelineEntry IncidentSeverity IncidentStatus
		platform/sysinfo: SystemComponent=Component
		integrations/brain: ModelReview
		contracts: NetworkCalibration CalibrationSpread TenantInvoice=InvoiceSummary RevenueFigures RevenueTaxRow
		contracts: MRRRow FXRateUsed RevenueReconciliation TaxSummaryRow TaxSummary
		contracts: OpsPaymentProviderOverride=PaymentProviderOverride
		integrations: IntegrationKind=KindInfo
		in modules/ops: PutFlagInput RunActionInput KillSwitchInput OwnerInput CreateTenantInput
		in modules/ops: UpdateTenantInput=TenantPatchInput SetModuleInput ReplayInput
		in modules/ops: CreateIncidentInput=IncidentInput PatchIncidentInput=IncidentPatch TimelineInput
		in modules/ops: ResolveIncidentInput=ResolveInput MaintenanceInput
	`},
	{"payments", `
		modules/payments: ProviderOverride=ProviderOverrideView Relationship ProviderAccount
		modules/payments: PaymentProvider=ProviderView PaymentDispute=Dispute WebhookEvent SettlementLine Settlement
		modules/payments: ProviderStats PaymentStats=Stats ConnectResult LinkResult PublicPaymentStatus=PublicStatus
		modules/payments: SimPage PaymentRefund=Refund PaymentStatus ProviderAccountStatus
		integrations/payment: NextAction PaymentMethodInfo=PaymentMethod ProviderCapabilities=Capabilities SimOutcome
		contracts: SettlementView=Settlement CheckoutMethod PaymentMode PaymentProviderName RefundStatus
	`},
	{"pilot", `
		modules/pilot: PilotAction=ActionView PilotAgent=AgentView PilotQuietHours=QuietHours
		modules/pilot: PilotPolicies=PoliciesView PilotStop=Stop PilotStopView=StopView
		modules/pilot: PilotShadowOutcome=ShadowOutcome PilotShadowAction=ShadowAction PilotShadow=ShadowView
		modules/pilot: PilotCallError=CallError PilotProposal=Proposal PilotRule=RuleView PilotProposals=ProposalsView
		modules/pilot: PilotApproval=Approval PilotApprovals=ApprovalsView PilotPolicy=Policy
		modules/pilot: PilotPolicyView=PolicyView PilotApprovalView=ApprovalView PilotApprovalStatus PilotMode
		modules/pilot: PilotProposalStatus
		contracts: AgentPrincipal
		in modules/pilot: PilotPolicyInput=PolicyInput
	`},
	{"play", `
		modules/play: Theme Eligibility Prize Campaign IssuedLink Link AuditCandidate PlayAudit Play Voucher
		modules/play: DistributionRow=DistRow VoucherStats CampaignStats OverviewStats PlaySettings=Settings
		modules/play: PublicPrize PublicCampaign PublicVoucher PublicResult PublicGame CampaignKind CampaignPhase
		modules/play: CampaignStatus PlayOutcome PrizeType VoucherStatus
		in modules/play: PrizeInput CampaignInput CampaignPatch IssueLinkInput
	`},
	{"pos", `
		modules/pos: Register Session SaleLine Payment Sale ReceiptSeller Receipt RefundAmount Return CashMovement
		modules/pos: MethodTotal CashSummary SessionReport CatalogueItem Catalogue SessionStatus
		contracts: TaxLine PosDayMethod=POSDayMethod PosDayFigures=POSDayFigures PosDay=POSDay PricingTerms
		in modules/pos: RegisterInput TenderInput SaleLineInput SaleInput ReturnInput MovementInput
	`},
	{"privacy", `
		modules/identity: WorkspaceExport WorkspaceClosure PrivacyView
		contracts: WorkspaceClosureView WorkspaceExportView ExportStatus ClosureStatus
		in modules/identity: ClosureInput
		in contracts: ClosureListParams=ClosureQuery
	`},
	{"pulse", `
		modules/pulse: RangeView ProfitTiles Tiles DayProfit DayPoint Freshness CampaignRow OrganicRow
		modules/pulse: Campaigns=CampaignsView AdRow SpendDay CampaignDetail=CampaignDetailView FunnelStep ChannelRow
		modules/pulse: Channels=ChannelsView WaterfallStep OrderAttribution=OrderAttributionView OrderTimeline
		modules/pulse: OrderEconomics=OrderEconomicsView OrderEconomicsLine=factLine OrderRow AdAccount=adAccountView
		modules/pulse: SyncResult Alert PulseSettings=Settings AttributionModel CogsSource
		modules/pulse: ShippingSource
		in modules/pulse: ConnectAdAccountInput=ConnectInput
	`},
	{"sales", `
		contracts: Customer Address MarketplaceRef SalesChannel=Channel
		modules/sales: OrderSource=Source OrderLine=Line StatusChange TaxSummary Order ReturnLine StatusCount
		modules/sales: ChannelGMV StatsWindow=Window CurrencyGMV SalesStats=Stats SalesDeliveryCharge=DeliveryCharge
		modules/sales: SalesMeta=Meta ShippingSettings DeliveryZone ReservationStatus
		in modules/sales: LineInput CreateOrderInput UpdateOrderInput TransitionInput ReasonInput CreateReturnInput
	`},
	{"shield", `
		contracts: Decision Reason RiskAssessment=Assessment Address CalibrationReport CalibrationBin CalibrationGroup
		contracts: CalibrationView AdvanceNextAction=PaymentNextAction ReasonCode
		modules/shield: Assessment AddressVerdict=AddressQuality Verification VoiceCall CallNumber NetworkNotice
		modules/shield: AdvancePayment ShipmentEvent Shipment SettlementResult BlacklistReport OrderView Stats
		modules/shield: AdvanceDisclosure=Disclosure AdvanceView AdvanceProviderOption PayStart ComplianceRule
		modules/shield: ComplianceView AdvanceMode AdvanceStatus CallStatus
		modules/shield: ShipmentStatus VerificationState
		in modules/shield: OverrideInput RefundInput RecordRefundInput BookInput SettlementInput ReportInput
	`},
	{"stock", `
		contracts: Address Quote OffSeasonBehavior ProductType PurchaseOrderState ReservationState
		modules/stock: Category Product StockLevel ImportRow ImportResult SearchResponse SearchResult PriceEvent
		modules/stock: BranchPrice TransferLine Transfer TransferCount Branch Warehouse Location Lot Quant Move
		modules/stock: Operation ReservationLine Reservation ReorderRule LowStockItem LowStockReport ReorderResult
		modules/stock: PurchaseOrderLine PurchaseOrder LocationKind OperationKind PriceEventKind
		modules/stock: PriceEventScope Tracking TransferState
		in modules/stock: CategoryInput CategoryPatch ProductInput ProductPatch ImportInput PriceEventInput
		in modules/stock: PriceEventPatch BranchPriceInput TransferInput BranchInput BranchPatch WarehouseInput
		in modules/stock: WarehousePatch LocationInput LotInput OperationLineInput OperationInput ReorderRuleInput
		in modules/stock: POLineInput POInput POPatch POReceiveInput
	`},
	{"try", `
		modules/try: Vec3 AssetMetadata TryAsset=Asset ShareLink Visit=Session FunnelCounts=Counts
		modules/try: TryAnalytics=Analytics DayFunnel=DayMetrics GroupFunnel=GroupMetrics ProductFunnel=ProductMetrics
		modules/try: FunnelMetrics=Metrics ViewerTheme TrySettings=Settings PublicAsset PublicPrice PublicProduct
		modules/try: ARSupport ViewerConfig=Viewer CheckoutCta=CheckoutCTA Experience VisitEventResult=EventResult
		modules/try: CheckoutResult AssetKind AssetStatus DeviceClass ExperienceState OsName ViewerMode VisitEventType
		in modules/try: CreateAssetInput=AssetInput UpdateAssetInput=AssetPatch CreateShareLinkInput=ShareLinkInput
		in modules/try: VisitEventInput=EventInput
	`},
}
