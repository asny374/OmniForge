// Typed bridge to Wails v2 Go backend (window.go.app.Service) and Wails runtime events.

import type {
  ADBDeviceInfo,
  ADBDeviceSummary,
  ApiResponse,
  AVBSigningKey,
  AVBSizeGuardResult,
  AVBTrustAnchor,
  AVBTrustAudit,
  BatchAVBPartitionUpdate,
  BootAnimBuildRequest,
  BootAnimBuildResult,
  BootImageInfo,
  BootModulesReport,
  BootRepackDirRequest,
  BootWorkDirSummary,
  BootstrapState,
  CloseRequestEvent,
  CompareModuleExportResult,
  ComparePortingRuleBundle,
  CompatPreflightReport,
  CrossFSFstabFixResult,
  DataCleanupResult,
  DataCleanupSummary,
  DebloatChecklistExport,
  DebloatDependencyReport,
  DebloatPreset,
  DebugCleanReport,
  DeviceLogAnalysis,
  DeviceLogExportResult,
  DeviceLogReplayResult,
  DeviceLogRetranslateResult,
  DeviceLogStatus,
  DevicePackageAuditReport,
  DiagnosticBundlePreview,
  DiskSpaceInfo,
  DownloadUpdateRequest,
  DropRecommendation,
  DroppedFileAnalysis,
  DTBOInspection,
  EffectiveConfig,
  ELFDependencyReport,
  EnforcingSwitchDiffPlan,
  ErofsAlgoReport,
  ErofsRepackOptions,
  ErofsRepackRequest,
  Ext4RepackOptions,
  Ext4RepackRequest,
  ExternalWorkTreeDiffReport,
  F2FSInfo,
  FastbootReplacement,
  FastbootProject,
  FastbootProjectBaseline,
  FastbootProjectSummary,
  FeedbackPreview,
  FeedbackSubmissionRequest,
  FeedbackSubmissionResult,
  FileContentDiff,
  FlashTemplateBundle,
  FlashTemplateOptions,
  ForceADBApplyRequest,
  ForceADBApplyResult,
  ForceADBLayerDiagnosis,
  ForceADBPresetSpec,
  FstabConsistencyReport,
  FstabFileInfo,
  FstabPatchOptions,
  FstabPatchResult,
  GAppsInspectResult,
  GlobalSettings,
  ImgToSdatRequest,
  KnowledgeSearchResult,
  LayerOverrides,
  LogDictEntry,
  LogDictMergeResult,
  LogEntry,
  LogFilter,
  MigrationExportResult,
  MigrationImportResult,
  ModuleTreePreview,
  OdexStripResult,
  PartitionWorkTreeSummary,
  PayloadInspection,
  PluginRunRequest,
  PluginWorkspaceInfo,
  PortingBoard,
  PortingCatalogEntry,
  PortingFeatureDiffReport,
  PortingInputInspection,
  PortingPartitionDecisionPlan,
  PortingPropMergeReport,
  PortingPreset,
  PortingPresetApplyResult,
  PortingDependencyAutofillPlan,
  PortingRecipeDiffPreview,
  PortingRecipeExportResult,
  PortingSnapshotManifest,
  PortingValidationIssue,
  PortingVintfDiffReport,
  PreFlashAuditReport,
  PreFlashAuditRequest,
  PropAlignRequest,
  PropAlignResult,
  PropEdit,
  PropOverrideChainReport,
  PropQuickPreset,
  PropSnapshot,
  QuickImageSummary,
  APKProcessRequest,
  APKVerifyResult,
  ExternalToolStatus,
  RecentFileItem,
  ROMInfo,
  RecipeCaptureRequest,
  RecipeCaptureResult,
  RecipeCompatibilityReport,
  RecipeEntry,
  ReleaseNotesExportBundle,
  RemoteExtractRequest,
  RootInjectAppRequest,
  SchemeCatalogMeta,
  SchemeDocument,
  SchemeDryRunInput,
  SchemeRunCommandsInspection,
  StructuredReleaseNotes,
  VintfAlignPatchPlan,
  VintfAlignReport,
  VintfAlignSelection,
  SchemeDryRunReport,
  SchemeEntry,
  SchemeMatchInput,
  SchemeMatchResult,
  SchemeRunRequest,
  SdatToImgRequest,
  SELinuxEnforcingPatchPlan,
  SELinuxEnforcingRequest,
  SELinuxEnforcingSession,
  SELinuxEvaluatedCandidate,
  SELinuxLogFileImport,
  SELinuxPatchApplyResult,
  SELinuxPatchPreview,
  SELinuxPatchRequest,
  SELinuxSecilcResult,
  SELinuxPolicyExtract,
  SemanticReplaceResult,
  SharedBlocksRepairResult,
  StagedUpdate,
  SuperFitSimulation,
  SuperReplacementItem,
  SystemThemeInfo,
  TaskCheckpoint,
  TaskSnapshot,
  TransferListInfo,
  UniversalModuleRequest,
  UpdateCheckResult,
  UserActionEvent,
  VendorBootBudgetReport,
  VendorBootInfo,
  VendorBootRepackOptions,
  VendorBootWorkDirSummary,
  WirelessADBRecord,
  WorkTreeDiffSummary,
  WorkTreeResourceScan,
  WorkspaceArchiveResult,
  WorkspaceStorageSummary,
} from '../types/models';

interface WailsServiceBinding {
  GetBootstrapState(): Promise<ApiResponse<BootstrapState>>;
  RefreshSystemTheme(): Promise<ApiResponse<SystemThemeInfo>>;
  UpdateSettings(next: GlobalSettings): Promise<ApiResponse<BootstrapState>>;
  ResetSettings(): Promise<ApiResponse<BootstrapState>>;
  FactoryReset(confirmation: string): Promise<ApiResponse<BootstrapState>>;
  SetLayerOverrides(
    scheme: LayerOverrides | null,
    project: LayerOverrides | null,
  ): Promise<ApiResponse<EffectiveConfig>>;
  QueryAppLogs(filter: LogFilter): Promise<ApiResponse<LogEntry[]>>;
  ExportAppLogsDialog(filter: LogFilter): Promise<ApiResponse<string>>;
  PickDirectoryDialog(title: string, currentPath: string): Promise<ApiResponse<string>>;
  OpenLogDirectory(): Promise<ApiResponse<string>>;
  OpenDirectory(dirPath: string): Promise<ApiResponse<string>>;
  OpenExistingDirectory(dirPath: string): Promise<ApiResponse<string>>;
  OpenAppDirectory(): Promise<ApiResponse<string>>;
  OpenExternalURL(rawURL: string): Promise<ApiResponse<string>>;
  HideToTray(): Promise<ApiResponse<boolean>>;
  ShowMainWindow(): Promise<ApiResponse<boolean>>;
  QuitApp(force: boolean): Promise<ApiResponse<boolean>>;
  CheckForUpdates(): Promise<ApiResponse<UpdateCheckResult>>;
  DownloadUpdate(req: DownloadUpdateRequest): Promise<ApiResponse<string>>;
  GetStagedUpdate(): Promise<ApiResponse<StagedUpdate | null>>;
  ApplyStagedUpdate(): Promise<ApiResponse<boolean>>;
  ExportSettingsMigrationPackDialog(): Promise<ApiResponse<MigrationExportResult>>;
  ImportSettingsMigrationPackDialog(): Promise<ApiResponse<MigrationImportResult>>;
  InspectDataCleanup(): Promise<ApiResponse<DataCleanupSummary>>;
  RunDataCleanup(retentionDays: number, keepLatest: number): Promise<ApiResponse<DataCleanupResult>>;
  GetPortingCatalog(): Promise<ApiResponse<PortingCatalogEntry[]>>;
  ListPortingBoards(): Promise<ApiResponse<PortingBoard[]>>;
  GetPortingBoard(id: string): Promise<ApiResponse<PortingBoard>>;
  CreatePortingBoard(name: string, portType: string): Promise<ApiResponse<PortingBoard>>;
  SavePortingBoard(board: PortingBoard): Promise<ApiResponse<PortingBoard>>;
  DeletePortingBoard(id: string, revision: number, generation: string): Promise<ApiResponse<boolean>>;
  PickPortingInputFile(kind: string): Promise<ApiResponse<string>>;
  InspectPortingInput(sourcePath: string, role: string): Promise<ApiResponse<PortingInputInspection>>;
  UnpackPortingInput(sourcePath: string, role: string): Promise<ApiResponse<string>>;
  UnpackPortingInputAllowIncremental(
    sourcePath: string,
    role: string,
    allowIncremental: boolean,
  ): Promise<ApiResponse<string>>;
  AnalyzePortingPartitions(
    donorPath: string,
    basePath: string,
    gsiPath: string,
    portType: string,
  ): Promise<ApiResponse<PortingPartitionDecisionPlan>>;
  AnalyzePortingProps(donorRoot: string, baseRoot: string): Promise<ApiResponse<PortingPropMergeReport>>;
  AnalyzePortingFeatures(donorRoot: string, baseRoot: string): Promise<ApiResponse<PortingFeatureDiffReport>>;
  ValidatePortingBoard(boardID: string): Promise<ApiResponse<PortingValidationIssue[]>>;
  RunPortingCard(boardID: string, cardID: string): Promise<ApiResponse<string>>;
  RunPortingBoard(boardID: string, startFromCardID: string): Promise<ApiResponse<string>>;
  ListPortingSnapshots(boardID: string): Promise<ApiResponse<PortingSnapshotManifest[]>>;
  RollbackPortingSnapshot(boardID: string, snapshotID: string): Promise<ApiResponse<PortingBoard>>;
  RollbackPortingSingleFile(boardID: string, snapshotID: string, targetPath: string): Promise<ApiResponse<boolean>>;
  ScanPortingVintf(donorRoot: string, baseRoot: string): Promise<ApiResponse<PortingVintfDiffReport>>;
  ScanPortingFstab(rootDir: string): Promise<ApiResponse<FstabFileInfo[]>>;
  CreatePortingBoardFromTemplate(templateType: string, name: string): Promise<ApiResponse<PortingBoard>>;
  ExportPortingRecipe(
    boardID: string,
    author: string,
    changeSummary: string,
  ): Promise<ApiResponse<PortingRecipeExportResult>>;
  ExportPortingRecipeFileDialog(boardID: string, author: string, changeSummary: string): Promise<ApiResponse<string>>;
  ExportPortingSingleCard(
    boardID: string,
    cardID: string,
    author: string,
  ): Promise<ApiResponse<PortingRecipeExportResult>>;
  PickPortingRecipeFile(): Promise<ApiResponse<string>>;
  PreviewPortingRecipeImport(currentBoardID: string, rawText: string): Promise<ApiResponse<PortingRecipeDiffPreview>>;
  ImportPortingRecipeAsBoard(rawText: string): Promise<ApiResponse<PortingBoard>>;
  ImportPortingSingleCard(boardID: string, rawText: string, targetCol: string): Promise<ApiResponse<PortingBoard>>;
  GeneratePortingReleaseNotes(boardID: string, cardID: string): Promise<ApiResponse<string>>;
  QueryDiskSpace(dirPath: string): Promise<ApiResponse<DiskSpaceInfo>>;
  GetTasks(): Promise<ApiResponse<TaskSnapshot[]>>;
  CancelTask(taskId: string): Promise<ApiResponse<boolean>>;
  RunFoundationSelfCheck(): Promise<ApiResponse<string>>;
  PickImageToolFile(tool: boolean): Promise<ApiResponse<string>>;
  PickImageFilesMulti(): Promise<ApiResponse<string[]>>;
  InspectPartitionImageQuick(source: string): Promise<ApiResponse<QuickImageSummary>>;
  UnpackPartitionsBatch(sources: string[], outputRoot: string): Promise<ApiResponse<string>>;
  PickFastbootArchive(): Promise<ApiResponse<string>>;
  PickCompareArchive(): Promise<ApiResponse<string>>;
  FirmwareHashes(
    action: string,
    payload: string,
  ): Promise<ApiResponse<{ name: string; sha256: string; source: string; model?: string; version?: string }[]>>;
  ExportFirmwareHashes(dir: string): Promise<ApiResponse<string>>;
  BrowsePartition(source: string, dir: string, leaf: string, page: number): Promise<ApiResponse<string>>;
  CompareFirmware(mode: string, left: string, right: string): Promise<ApiResponse<string>>;
  InspectCompareFileDiff(
    mode: string,
    left: string,
    right: string,
    relPath: string,
  ): Promise<ApiResponse<FileContentDiff>>;
  ListForceADBPresets(): Promise<ApiResponse<ForceADBPresetSpec[]>>;
  ApplyForceADB(req: ForceADBApplyRequest): Promise<ApiResponse<ForceADBApplyResult>>;
  DiagnoseDeviceForceADB(
    backend: string,
    adbPath: string,
    serverAddr: string,
    serial: string,
  ): Promise<ApiResponse<ForceADBLayerDiagnosis>>;
  ExtractSELinuxRulesFromDeviceLogs(): Promise<ApiResponse<SELinuxPolicyExtract>>;
  ExportSELinuxRulesDialog(): Promise<ApiResponse<string>>;
  PreviewFastboot(source: string): Promise<ApiResponse<string>>;
  InspectPartitionAVB(source: string): Promise<ApiResponse<string>>;
  InspectVBMetaForSigning(source: string): Promise<ApiResponse<string>>;
  PickAVBTrustAnchor(): Promise<ApiResponse<AVBTrustAnchor | null>>;
  PickAVBSigningKey(): Promise<ApiResponse<AVBSigningKey | null>>;
  ListAVBKeys(): Promise<ApiResponse<AVBSigningKey[]>>;
  SaveAVBKey(path: string, sha256: string): Promise<ApiResponse<AVBSigningKey>>;
  RemoveAVBKey(sha256: string): Promise<ApiResponse<boolean>>;
  SignStandaloneVBMeta(
    source: string,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  SignStandaloneVBMetaWithFlags(
    source: string,
    keyPath: string,
    keySHA256: string,
    flags: number,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  SignPartitionAVBSparseFooter(
    source: string,
    payload: string,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  SignPartitionAVBHashFooter(
    source: string,
    payload: string,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  UpdateVBMetaChainKey(
    source: string,
    partition: string,
    child: string,
    childSHA: string,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  UpdateVBMetaPartitionHash(
    source: string,
    partition: string,
    replacement: string,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  CheckFastbootTrust(previewId: string, selected: AVBTrustAnchor): Promise<ApiResponse<AVBTrustAudit>>;
  AuditFastbootHashesWithTrust(
    previewId: string,
    scratch: string,
    selected: AVBTrustAnchor | null,
  ): Promise<ApiResponse<string>>;
  AuditFastbootFactoryChecksums(previewId: string): Promise<ApiResponse<string>>;
  ExtractFastbootImage(previewId: string, member: string, outputRoot: string): Promise<ApiResponse<string>>;
  ImportFastbootProject(previewId: string, members: string[], outputRoot: string): Promise<ApiResponse<string>>;
  ListFastbootProjects(): Promise<ApiResponse<FastbootProjectSummary[]>>;
  OpenFastbootProject(id: string): Promise<ApiResponse<FastbootProject>>;
  PreviewFastbootProject(id: string): Promise<ApiResponse<string>>;
  RunFastbootProjectAudit(id: string, selected: AVBTrustAnchor | null): Promise<ApiResponse<string>>;
  GetFastbootProjectBaseline(id: string): Promise<ApiResponse<FastbootProjectBaseline | null>>;
  SignFastbootChainRepair(
    previewID: string,
    replacements: FastbootReplacement[],
    member: string,
    vbmetaMember: string,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
    anchorPath: string,
  ): Promise<ApiResponse<string>>;
  SignFastbootHashRepair(
    previewID: string,
    replacements: FastbootReplacement[],
    member: string,
    vbmetaMember: string,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  SignFastbootFlagsRepair(
    previewID: string,
    replacements: FastbootReplacement[],
    vbmetaMember: string,
    flags: number,
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  RepackFastbootWithTrust(
    previewID: string,
    replacements: FastbootReplacement[],
    outputRoot: string,
    selected: AVBTrustAnchor | null,
  ): Promise<ApiResponse<string>>;
  ExportFastbootScriptPackage(
    previewID: string,
    replacements: FastbootReplacement[],
    outputRoot: string,
    selected: AVBTrustAnchor | null,
  ): Promise<ApiResponse<string>>;
  RunErofsExperiment(source: string, tarTool: string, sample: boolean): Promise<ApiResponse<string>>;
  UnpackPartitionTo(source: string, outputRoot: string): Promise<ApiResponse<string>>;
  ScanCompositeImage(source: string): Promise<ApiResponse<string>>;
  ExtractCompositeSegment(scanId: string, index: number, outputRoot: string): Promise<ApiResponse<string>>;
  ExtractCompositeSegments(scanId: string, indices: number[], outputRoot: string): Promise<ApiResponse<string>>;
  ReplaceCompositeSegment(
    scanId: string,
    index: number,
    replacement: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  RepackExt4(workTree: string): Promise<ApiResponse<string>>;
  RepackExt4WithOptions(req: Ext4RepackOptions): Promise<ApiResponse<string>>;
  RepackErofs(workTree: string): Promise<ApiResponse<string>>;
  RepackErofsWithOptions(req: ErofsRepackOptions): Promise<ApiResponse<string>>;
  PreviewSuper(source: string, slot: number): Promise<ApiResponse<string>>;
  ExtractSuperPartition(previewId: string, name: string): Promise<ApiResponse<string>>;
  ExtractSuperPartitionsBatch(previewId: string, names: string[], outputRoot: string): Promise<ApiResponse<string>>;
  RepackSuper(previewId: string, name: string, replacement: string): Promise<ApiResponse<string>>;
  RepackSuperWithOptions(
    previewId: string,
    replacements: SuperReplacementItem[],
    sparseMode: string,
    allowResize: boolean,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  UnpackBootImage(imagePath: string, outputRoot: string): Promise<ApiResponse<string>>;
  UnpackBootImageWithEngine(imagePath: string, outputRoot: string, engine: string): Promise<ApiResponse<string>>;
  RepackBootImage(req: BootRepackDirRequest): Promise<ApiResponse<string>>;
  ListBootWorkDirs(): Promise<ApiResponse<BootWorkDirSummary[]>>;
  ListPropFiles(workTree: string): Promise<ApiResponse<string[]>>;
  PickPropFile(workTree: string): Promise<ApiResponse<string>>;
  ReadProp(workTree: string, file: string): Promise<ApiResponse<PropSnapshot>>;
  EditProp(workTree: string, file: string, expected: string, edit: PropEdit): Promise<ApiResponse<PropSnapshot>>;
  RestoreProp(workTree: string, file: string, expected: string, revision: number): Promise<ApiResponse<PropSnapshot>>;
  ExportPropHistory(workTree: string, file: string): Promise<ApiResponse<string>>;
  ExportExt4Layout(workTree: string, file: string, expected: string, source: string): Promise<ApiResponse<string>>;
  GetSchemeCatalogMeta(): Promise<ApiResponse<SchemeCatalogMeta>>;
  ListSchemes(): Promise<ApiResponse<SchemeEntry[]>>;
  ValidateSchemeYAML(rawYAML: string): Promise<ApiResponse<SchemeDocument>>;
  FormatSchemeDocumentYAML(doc: SchemeDocument): Promise<ApiResponse<string>>;
  SaveUserSchemeYAML(id: string, rawYAML: string): Promise<ApiResponse<SchemeEntry>>;
  SaveUserSchemeDocument(id: string, doc: SchemeDocument): Promise<ApiResponse<SchemeEntry>>;
  CloneBuiltinScheme(builtinID: string, customName: string): Promise<ApiResponse<SchemeEntry>>;
  DeleteUserScheme(id: string): Promise<ApiResponse<boolean>>;
  ActivateScheme(id: string): Promise<ApiResponse<BootstrapState>>;
  ImportSchemeDialog(): Promise<ApiResponse<SchemeEntry | null>>;
  ExportSchemeDialog(id: string): Promise<ApiResponse<string>>;
  DryRunScheme(rawYAML: string, input: SchemeDryRunInput): Promise<ApiResponse<SchemeDryRunReport>>;
  MatchSchemes(input: SchemeMatchInput): Promise<ApiResponse<SchemeMatchResult>>;
  PickSchemeInputFile(): Promise<ApiResponse<string>>;
  RunSchemePipeline(req: SchemeRunRequest): Promise<ApiResponse<string>>;
  InspectSchemeRunCommands(schemeID: string, rawYAML: string): Promise<ApiResponse<string[]>>;
  InspectROMIdentifier(input: string): Promise<ApiResponse<ROMInfo>>;
  PreviewOutputNameTemplate(template: string, sampleInput: string, format: string): Promise<ApiResponse<string>>;
  ListWorkspaceStorage(): Promise<ApiResponse<WorkspaceStorageSummary>>;
  DeleteWorkspaceItem(targetPath: string): Promise<ApiResponse<WorkspaceStorageSummary>>;
  ScanDebloatApps(workTree: string): Promise<ApiResponse<string>>;
  ExportDebloatChecklist(
    workTree: string,
    mode: string,
    relPaths: string[],
  ): Promise<ApiResponse<DebloatChecklistExport>>;
  BuildDebloatModule(workTree: string, relPaths: string[], outputRoot: string): Promise<ApiResponse<string>>;
  ApplyDebloatRemove(workTree: string, relPaths: string[], confirmed: boolean): Promise<ApiResponse<string>>;
  ListDebloatPresets(): Promise<ApiResponse<DebloatPreset[]>>;
  SaveDebloatPreset(preset: DebloatPreset): Promise<ApiResponse<DebloatPreset>>;
  DeleteDebloatPreset(id: string): Promise<ApiResponse<boolean>>;
  ImportDebloatPresetDialog(): Promise<ApiResponse<DebloatPreset | null>>;
  ExportDebloatPresetDialog(id: string): Promise<ApiResponse<string>>;
  ListRecipes(): Promise<ApiResponse<RecipeEntry[]>>;
  CaptureProjectRecipe(req: RecipeCaptureRequest): Promise<ApiResponse<RecipeCaptureResult>>;
  SaveRecipeYAML(id: string, rawYAML: string): Promise<ApiResponse<RecipeEntry>>;
  DeleteRecipe(id: string): Promise<ApiResponse<boolean>>;
  ImportRecipeDialog(): Promise<ApiResponse<RecipeEntry | null>>;
  ExportRecipeDialog(id: string): Promise<ApiResponse<string>>;
  CheckRecipeCompatibility(id: string, targetWorkTree: string): Promise<ApiResponse<RecipeCompatibilityReport>>;
  ReplayRecipe(
    id: string,
    targetWorkTree: string,
    outputRoot: string,
    confirmRemove: boolean,
  ): Promise<ApiResponse<string>>;
  ListPartitionWorkTrees(): Promise<ApiResponse<PartitionWorkTreeSummary[]>>;
  ReplayRecipeBatch(
    id: string,
    targetWorkTrees: string[],
    outputRoot: string,
    confirmRemove: boolean,
  ): Promise<ApiResponse<string>>;
  ListPlugins(): Promise<ApiResponse<PluginWorkspaceInfo>>;
  OpenPluginsDirectory(): Promise<ApiResponse<string>>;
  PickPluginInputFile(): Promise<ApiResponse<string>>;
  RunPluginTask(req: PluginRunRequest): Promise<ApiResponse<string>>;
  PickBootImageFile(): Promise<ApiResponse<string>>;
  PickRootPayloadFile(title: string): Promise<ApiResponse<string>>;
  InspectBootImage(imagePath: string): Promise<ApiResponse<BootImageInfo>>;
  RunRootInjection(req: RootInjectAppRequest): Promise<ApiResponse<string>>;
  PickSemanticFile(kind: string): Promise<ApiResponse<string>>;
  ScanWorkTreeResources(workTree: string): Promise<ApiResponse<WorkTreeResourceScan>>;
  ReplaceWorkTreeBootAnimation(
    workTree: string,
    targetRelPath: string,
    zipPath: string,
    enforceStore: boolean,
  ): Promise<ApiResponse<SemanticReplaceResult>>;
  ReplaceWorkTreeFont(
    workTree: string,
    targetRelPath: string,
    fontPath: string,
  ): Promise<ApiResponse<SemanticReplaceResult>>;
  ReplaceWorkTreeImage(
    workTree: string,
    targetRelPath: string,
    imgPath: string,
  ): Promise<ApiResponse<SemanticReplaceResult>>;
  InspectGAppsPackage(zipPath: string): Promise<ApiResponse<GAppsInspectResult>>;
  ApplyGAppsPackage(workTree: string, zipPath: string, mode: string, outputRoot: string): Promise<ApiResponse<string>>;
  StripRedundantOdex(workTree: string, relPaths: string[]): Promise<ApiResponse<OdexStripResult>>;
  PickPayloadFile(): Promise<ApiResponse<string>>;
  PickXZBinary(): Promise<ApiResponse<string>>;
  PickPayloadPartitionImages(): Promise<ApiResponse<string[]>>;
  InspectPayload(path: string): Promise<ApiResponse<PayloadInspection>>;
  ExtractPayloadPartitions(
    inputPath: string,
    partitions: string[],
    outputRoot: string,
    xzToolPath: string,
  ): Promise<ApiResponse<string>>;
  ExtractPayloadPartitionsAllowIncremental(
    inputPath: string,
    partitions: string[],
    outputRoot: string,
    xzToolPath: string,
    allowIncremental: boolean,
  ): Promise<ApiResponse<string>>;
  GeneratePayloadStructure(partitionPaths: string[], outputRoot: string): Promise<ApiResponse<string>>;
  ListADBDevices(backend: string, adbPath: string, serverAddr: string): Promise<ApiResponse<ADBDeviceSummary[]>>;
  PairADBWireless(
    backend: string,
    adbPath: string,
    serverAddr: string,
    addr: string,
    code: string,
  ): Promise<ApiResponse<string>>;
  ConnectADBWireless(backend: string, adbPath: string, serverAddr: string, addr: string): Promise<ApiResponse<string>>;
  GetADBDeviceInfo(
    backend: string,
    adbPath: string,
    serverAddr: string,
    serial: string,
  ): Promise<ApiResponse<ADBDeviceInfo>>;
  ExportDeviceInfoDialog(info: ADBDeviceInfo): Promise<ApiResponse<string>>;
  StartDeviceLogCapture(
    backend: string,
    adbPath: string,
    serverAddr: string,
    serial: string,
    filterSpec: string,
  ): Promise<ApiResponse<DeviceLogStatus>>;
  StopDeviceLogCapture(): Promise<ApiResponse<DeviceLogStatus>>;
  GetDeviceLogStatus(): Promise<ApiResponse<DeviceLogStatus>>;
  LoadDeviceLogFileDialog(): Promise<ApiResponse<DeviceLogReplayResult>>;
  AnalyzeCurrentDeviceLogs(): Promise<ApiResponse<DeviceLogAnalysis>>;
  ExportDeviceLogsDialog(translated: boolean): Promise<ApiResponse<DeviceLogExportResult>>;
  ExportFilteredDeviceLogsDialog(filter: LogFilter): Promise<ApiResponse<DeviceLogExportResult>>;
  OpenDeviceLogDirectory(): Promise<ApiResponse<string>>;
  GetLogDictionary(): Promise<ApiResponse<LogDictEntry[]>>;
  SaveLogDictionary(entries: LogDictEntry[]): Promise<ApiResponse<LogDictEntry[]>>;
  ResetLogDictionary(): Promise<ApiResponse<LogDictEntry[]>>;
  MergeBuiltinLogDictionary(): Promise<ApiResponse<LogDictMergeResult>>;
  RetranslateCurrentDeviceLogs(): Promise<ApiResponse<DeviceLogRetranslateResult>>;
  PreviewLogTranslation(sampleLine: string): Promise<ApiResponse<string>>;
  ImportLogDictionaryDialog(): Promise<ApiResponse<LogDictEntry[]>>;
  ExportLogDictionaryDialog(): Promise<ApiResponse<string>>;
  ListTaskCheckpoints(): Promise<ApiResponse<TaskCheckpoint[]>>;
  ResumeTaskCheckpoint(id: string): Promise<ApiResponse<string>>;
  DeleteTaskCheckpoint(id: string): Promise<ApiResponse<boolean>>;
  ClearCompletedCheckpoints(): Promise<ApiResponse<number>>;
  GetProjectAuditEntries(): Promise<ApiResponse<LogEntry[]>>;
  ExportProjectAuditDialog(): Promise<ApiResponse<string>>;
  ExportProjectAuditFilteredDialog(filter: LogFilter): Promise<ApiResponse<string>>;

  // Wave 2 Bindings
  InspectDroppedPath(path: string): Promise<ApiResponse<DroppedFileAnalysis>>;
  DiffWorkTreeForModule(workTree: string): Promise<ApiResponse<WorkTreeDiffSummary>>;
  BuildUniversalModuleZIP(req: UniversalModuleRequest): Promise<ApiResponse<string>>;
  InspectVendorBoot(imagePath: string): Promise<ApiResponse<VendorBootInfo>>;
  UnpackVendorBoot(imagePath: string, outputRoot: string): Promise<ApiResponse<string>>;
  UnpackVendorBootWithEngine(imagePath: string, outputRoot: string, engine: string): Promise<ApiResponse<string>>;
  RepackVendorBoot(workDir: string, opts: VendorBootRepackOptions, outputRoot: string): Promise<ApiResponse<string>>;
  ListVendorBootWorkDirs(): Promise<ApiResponse<VendorBootWorkDirSummary[]>>;
  ScanFstabInDir(rootDir: string): Promise<ApiResponse<FstabFileInfo[]>>;
  PatchFstabInDir(rootDir: string, relPath: string, opts: FstabPatchOptions): Promise<ApiResponse<FstabPatchResult>>;
  PickSdatFile(title: string): Promise<ApiResponse<string>>;
  PickBrotliBinary(): Promise<ApiResponse<string>>;
  InspectCompanionTransferList(dataPath: string): Promise<ApiResponse<TransferListInfo | null>>;
  InspectSdatTransferList(transferListPath: string): Promise<ApiResponse<TransferListInfo>>;
  InspectZipSdatPartitions(zipPath: string): Promise<ApiResponse<string[]>>;
  RunSdatToImg(req: SdatToImgRequest, outputRoot: string): Promise<ApiResponse<string>>;
  RunImgToSdat(req: ImgToSdatRequest, outputRoot: string): Promise<ApiResponse<string>>;
  InspectF2FSImage(imagePath: string): Promise<ApiResponse<F2FSInfo>>;
  ExtractF2FSImage(imagePath: string, outputRoot: string): Promise<ApiResponse<string>>;
  ConvertPartitionFilesystem(
    workTree: string,
    targetFS: string,
    ext4Req: Ext4RepackRequest,
    erofsReq: ErofsRepackRequest,
  ): Promise<ApiResponse<string>>;
  InspectRemotePayloadURL(rawURL: string): Promise<ApiResponse<PayloadInspection>>;
  ExtractRemotePayloadPartitions(req: RemoteExtractRequest, outputRoot: string): Promise<ApiResponse<string>>;
  AuditADBInstalledPackages(
    backend: string,
    serverAddr: string,
    adbPath: string,
    serial: string,
  ): Promise<ApiResponse<DevicePackageAuditReport>>;
  BuildModuleFromADBPackageAudit(
    replacePaths: string[],
    moduleName: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;

  // Pillar 3 & Pillar 4 Bindings (Diagnostics Telemetry + Smart Penetrating Unpack)
  LogFrontendDiagnostic(
    level: string,
    tag: string,
    caller: string,
    message: string,
    detail: string,
    durationMs: number,
  ): Promise<ApiResponse<boolean>>;
  LogFrontendRPC(
    method: string,
    argsSummary: string,
    durationMs: number,
    ok: boolean,
    errCode: string,
  ): Promise<ApiResponse<boolean>>;
  SetLogLevelQuick(level: string): Promise<ApiResponse<string>>;
  PreviewDiagnosticBundle(filter: LogFilter): Promise<ApiResponse<DiagnosticBundlePreview>>;
  ExportDiagnosticBundleDialog(filter: LogFilter): Promise<ApiResponse<string>>;

  // v2.0.0 Complementary Addon Bindings
  ExportCompareDiffToModule(
    mode: string,
    left: string,
    right: string,
    selectedPaths: string[],
    outputDir: string,
    moduleName: string,
  ): Promise<ApiResponse<CompareModuleExportResult>>;
  BuildComparePortingRules(
    mode: string,
    left: string,
    right: string,
    selectedPaths: string[],
  ): Promise<ApiResponse<ComparePortingRuleBundle>>;
  RunWorkTreeSlimAndRepack(workTree: string, relPaths: string[]): Promise<ApiResponse<string>>;
  ExportPayloadManifestDialog(inputPath: string): Promise<ApiResponse<string>>;
  SimulateSuperFit(
    repackedImgPath: string,
    partitionName: string,
    superPath: string,
  ): Promise<ApiResponse<SuperFitSimulation>>;
  AutoFixCrossFSFstab(
    fstabRootDir: string,
    partitionName: string,
    targetFS: string,
    apply: boolean,
  ): Promise<ApiResponse<CrossFSFstabFixResult>>;
  DiffWorkTreeExternalChanges(workTree: string): Promise<ApiResponse<ExternalWorkTreeDiffReport>>;
  InspectBootModules(workDir: string, kernelBanner: string): Promise<ApiResponse<BootModulesReport>>;
  PickDTBOFile(): Promise<ApiResponse<string>>;
  InspectDTBOImage(imagePath: string): Promise<ApiResponse<DTBOInspection>>;
  CheckDebloatDependencies(workTree: string, selectedRelPaths: string[]): Promise<ApiResponse<DebloatDependencyReport>>;
  ListPropQuickPresets(): Promise<ApiResponse<PropQuickPreset[]>>;
  PickBootAnimSources(): Promise<ApiResponse<string[]>>;
  BuildBootAnimationZIP(req: BootAnimBuildRequest): Promise<ApiResponse<BootAnimBuildResult>>;
  PreviewUniversalModuleTree(req: UniversalModuleRequest): Promise<ApiResponse<ModuleTreePreview>>;
  ScanWorkTreeDebugFlags(workTree: string): Promise<ApiResponse<DebugCleanReport>>;
  CleanWorkTreeDebugFlags(workTree: string): Promise<ApiResponse<DebugCleanReport>>;
  RunPreFlashHealthAudit(req: PreFlashAuditRequest): Promise<ApiResponse<PreFlashAuditReport>>;
  CheckAVBPartitionSizeGuard(
    originalImgPath: string,
    replacementImgPath: string,
  ): Promise<ApiResponse<AVBSizeGuardResult>>;
  RunBatchAVBChainSign(
    vbmetaPath: string,
    updates: BatchAVBPartitionUpdate[],
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  ExportRedactedHelpBundleDialog(info: ADBDeviceInfo | null): Promise<ApiResponse<string>>;
  PullDeviceConfigForDiff(
    backend: string,
    adbPath: string,
    serverAddr: string,
    serial: string,
    remotePath: string,
  ): Promise<ApiResponse<string>>;
  ListSavedWirelessADB(): Promise<ApiResponse<WirelessADBRecord[]>>;
  SaveWirelessADB(addr: string, label: string): Promise<ApiResponse<WirelessADBRecord[]>>;
  DeleteWirelessADB(addr: string): Promise<ApiResponse<WirelessADBRecord[]>>;
  CheckPortingELFDependencies(
    targetRoot: string,
    donorRoot: string,
    specificRelPaths: string[],
  ): Promise<ApiResponse<ELFDependencyReport>>;
  CancelPortingRun(boardID: string): Promise<ApiResponse<boolean>>;
  BuildBoardAutoReleaseAudit(boardID: string): Promise<ApiResponse<string>>;
  ClonePortingBoard(boardID: string, newName: string): Promise<ApiResponse<PortingBoard>>;
  RecommendForDroppedPath(targetPath: string): Promise<ApiResponse<DropRecommendation>>;
  PickMultipleSchemeInputs(): Promise<ApiResponse<string[]>>;
  RunSchemeBatchFolders(schemeID: string, inputPaths: string[], outputRoot: string): Promise<ApiResponse<string>>;
  RunSchemeBatchFoldersConfirmed(
    schemeID: string,
    inputPaths: string[],
    outputRoot: string,
    confirmRunCommand: boolean,
    approvedCommandHashes: string[],
  ): Promise<ApiResponse<string>>;
  ArchiveWorkspaceWorkTrees(targetPaths: string[]): Promise<ApiResponse<WorkspaceArchiveResult>>;
  ListRecentFiles(): Promise<ApiResponse<RecentFileItem[]>>;
  RecordRecentFile(kind: string, filePath: string): Promise<ApiResponse<RecentFileItem[]>>;
  InspectExternalTools(): Promise<ApiResponse<ExternalToolStatus[]>>;
  PickExternalToolBinary(toolName: string): Promise<ApiResponse<string>>;
  PickAPKFile(kind: string): Promise<ApiResponse<string>>;
  CompileAndSignAPK(req: APKProcessRequest): Promise<ApiResponse<string>>;
  VerifyAPKSignature(apkPath: string): Promise<ApiResponse<APKVerifyResult>>;
  PickAndParseSELinuxDeniedLogFile(): Promise<ApiResponse<SELinuxLogFileImport>>;
  ParseSELinuxDeniedLogText(rawText: string): Promise<ApiResponse<SELinuxPolicyExtract>>;
  DiscoverSELinuxPolicyFiles(workTreeRoot: string): Promise<ApiResponse<string[]>>;
  PreviewSELinuxPolicyPatch(req: SELinuxPatchRequest): Promise<ApiResponse<SELinuxPatchPreview>>;
  ApplySELinuxPolicyPatch(req: SELinuxPatchRequest): Promise<ApiResponse<SELinuxPatchApplyResult>>;
  UnpackFastbootSelection(
    previewId: string,
    members: string[],
    penetrateSuper: boolean,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  UnpackFastbootProjectBatch(projectId: string, penetrateSuper: boolean): Promise<ApiResponse<string>>;
  ExtractAndUnpackPayload(
    inputPath: string,
    partitions: string[],
    outputRoot: string,
    xzToolPath: string,
    penetrateSuper: boolean,
  ): Promise<ApiResponse<string>>;
  ExtractAndUnpackPayloadAllowIncremental(
    inputPath: string,
    partitions: string[],
    outputRoot: string,
    xzToolPath: string,
    penetrateSuper: boolean,
    allowIncremental: boolean,
  ): Promise<ApiResponse<string>>;
  ExtractAndUnpackRemotePayload(
    req: RemoteExtractRequest,
    outputRoot: string,
    penetrateSuper: boolean,
  ): Promise<ApiResponse<string>>;
  SmartUnpackImages(sources: string[], penetrateSuper: boolean, outputRoot: string): Promise<ApiResponse<string>>;
  RunSdatZipBatch(
    zipPath: string,
    partitions: string[],
    brotliToolPath: string,
    autoUnpack: boolean,
    outputRoot: string,
  ): Promise<ApiResponse<string>>;
  ListPortingPresets(): Promise<ApiResponse<PortingPreset[]>>;
  ApplyPortingPresetsToBoard(boardID: string, presetIDs: string[]): Promise<ApiResponse<PortingPresetApplyResult>>;
  SearchPortingWorkTreeFiles(rootDir: string, fileName: string): Promise<ApiResponse<string[]>>;
  InspectPartitionSharedBlocks(imagePath: string): Promise<ApiResponse<QuickImageSummary>>;
  BuildPortingDependencyAutofill(
    targetRoot: string,
    donorRoot: string,
    specificRelPaths: string[],
  ): Promise<ApiResponse<PortingDependencyAutofillPlan>>;
  ApplyPortingDependencyAutofillToBoard(
    boardID: string,
    targetRoot: string,
    donorRoot: string,
    specificRelPaths: string[],
  ): Promise<ApiResponse<PortingDependencyAutofillPlan>>;
  VerifySELinuxPolicyWithSecilc(workTreeRoot: string, targetRelPath: string): Promise<ApiResponse<SELinuxSecilcResult>>;
  LogUserAction(action: string, target: string, detail: string): Promise<ApiResponse<boolean>>;
  LogUserActionBatch(events: UserActionEvent[]): Promise<ApiResponse<number>>;
  PreviewFeedbackBundle(): Promise<ApiResponse<FeedbackPreview>>;
  SubmitFeedback(req: FeedbackSubmissionRequest): Promise<ApiResponse<FeedbackSubmissionResult>>;
  RevealFileInExplorer(filePath: string): Promise<ApiResponse<string>>;
  RunPortingCompatPreflight(donorPath: string, basePath: string): Promise<ApiResponse<CompatPreflightReport>>;
  RunBoardCompatPreflight(boardID: string): Promise<ApiResponse<CompatPreflightReport>>;
  AnalyzePropOverrideChain(rootDir: string): Promise<ApiResponse<PropOverrideChainReport>>;
  PreviewPropConsistencyAlign(req: PropAlignRequest): Promise<ApiResponse<PropAlignResult>>;
  ApplyPropConsistencyAlign(req: PropAlignRequest): Promise<ApiResponse<PropAlignResult>>;
  EvaluateSELinuxEnforcingCandidates(req: SELinuxEnforcingRequest): Promise<ApiResponse<SELinuxEvaluatedCandidate[]>>;
  PreviewSELinuxEnforcingPatch(req: SELinuxEnforcingRequest): Promise<ApiResponse<SELinuxEnforcingPatchPlan>>;
  ApplySELinuxEnforcingPatch(req: SELinuxEnforcingRequest): Promise<ApiResponse<SELinuxEnforcingSession>>;
  PreviewSELinuxEnforcingSwitch(workTreeRoot: string): Promise<ApiResponse<EnforcingSwitchDiffPlan>>;
  UnshareExt4SharedBlocks(srcImg: string, outImg: string): Promise<ApiResponse<SharedBlocksRepairResult>>;
  DetectErofsCompressionSupport(kernelOrBootDir: string, manualAlgo: string): Promise<ApiResponse<ErofsAlgoReport>>;
  ValidateFstabConsistency(
    rootDir: string,
    relPath: string,
    actualPartitionFS: Record<string, string>,
  ): Promise<ApiResponse<FstabConsistencyReport>>;
  InspectVendorBootBudget(workDir: string, overrideLimitBytes: number): Promise<ApiResponse<VendorBootBudgetReport>>;
  AlignPortingVintf(
    donorRoot: string,
    baseRoot: string,
    fileFilter: string,
    ifaceFilter: string,
  ): Promise<ApiResponse<VintfAlignReport>>;
  PreviewPortingVintfPatch(
    donorRoot: string,
    baseRoot: string,
    selections: VintfAlignSelection[],
  ): Promise<ApiResponse<VintfAlignPatchPlan>>;
  ApplyPortingVintfPatch(
    boardID: string,
    cardID: string,
    donorRoot: string,
    baseRoot: string,
    selections: VintfAlignSelection[],
  ): Promise<ApiResponse<VintfAlignPatchPlan>>;
  SearchKnowledgeBase(query: string): Promise<ApiResponse<KnowledgeSearchResult>>;
  AutofillStructuredReleaseNotes(boardID: string, outputDir: string): Promise<ApiResponse<StructuredReleaseNotes>>;
  ExportStructuredReleaseNotes(notes: StructuredReleaseNotes): Promise<ApiResponse<ReleaseNotesExportBundle>>;
  InspectSchemeRunCommandsDetailed(
    schemeID: string,
    rawYAML: string,
  ): Promise<ApiResponse<SchemeRunCommandsInspection>>;
  ResumeTaskWithCommandConfirmation(cpID: string, approvedCommandHashes: string[]): Promise<ApiResponse<string>>;
  GenerateFlashTemplates(opts: FlashTemplateOptions): Promise<ApiResponse<FlashTemplateBundle>>;
  ExportTwrpSkeletonZip(opts: FlashTemplateOptions, destZipPath: string): Promise<ApiResponse<string>>;
}

interface WailsRuntime {
  EventsOn(eventName: string, callback: (...data: unknown[]) => void): () => void;
}

declare global {
  interface Window {
    go?: {
      app?: {
        Service?: WailsServiceBinding;
      };
    };
    runtime?: WailsRuntime;
  }
}

const TELEMETRY_SLOW_MS = 800;

function shouldSkipTelemetry(method: string): boolean {
  if (
    method === 'LogFrontendDiagnostic' ||
    method === 'LogFrontendRPC' ||
    method === 'LogUserAction' ||
    method === 'LogUserActionBatch' ||
    method === 'QueryAppLogs'
  ) {
    return true;
  }
  if (method.startsWith('Pick')) return true;
  if (method.startsWith('Export') && method.endsWith('Dialog')) return true;
  if (method.startsWith('Open') && method.endsWith('Directory')) return true;
  return false;
}

function summarizeArg(arg: unknown): string {
  if (arg === null || arg === undefined) return String(arg);
  if (typeof arg === 'boolean' || typeof arg === 'number') return String(arg);
  if (typeof arg === 'string') {
    const clean = arg.replace(/\s+/g, ' ').trim();
    return clean.length > 64 ? `${clean.slice(0, 61)}...` : clean;
  }
  if (Array.isArray(arg)) {
    return `[len=${arg.length}]`;
  }
  if (typeof arg === 'object') {
    const keys = Object.keys(arg as Record<string, unknown>)
      .filter((k) => !/key|secret|token|pass/i.test(k))
      .slice(0, 6);
    return `{${keys.join(',')}}`;
  }
  return typeof arg;
}

function summarizeArgs(args: unknown[]): string {
  const joined = args.map(summarizeArg).join(', ');
  return joined.length > 200 ? `${joined.slice(0, 197)}...` : joined;
}

let cachedRawSvc: WailsServiceBinding | null = null;
let cachedProxySvc: WailsServiceBinding | null = null;

function getService(): WailsServiceBinding {
  const svc = window.go?.app?.Service;
  if (!svc) {
    throw new Error('Wails 后端绑定尚未就绪，请在 OmniForge 桌面客户端中运行。');
  }
  if (cachedRawSvc === svc && cachedProxySvc) {
    return cachedProxySvc;
  }
  cachedRawSvc = svc;
  cachedProxySvc = new Proxy(svc, {
    get(target, prop, receiver) {
      const value = Reflect.get(target, prop, receiver);
      if (typeof value !== 'function' || typeof prop !== 'string' || shouldSkipTelemetry(prop)) {
        return value;
      }
      return (...args: unknown[]) => {
        const startedAt = typeof performance !== 'undefined' ? performance.now() : Date.now();
        const report = (ok: boolean, errCode: string) => {
          const elapsed = Math.round((typeof performance !== 'undefined' ? performance.now() : Date.now()) - startedAt);
          if (!ok || elapsed >= TELEMETRY_SLOW_MS) {
            try {
              const fn = target.LogFrontendRPC;
              if (typeof fn === 'function') {
                void Promise.resolve(fn.call(target, prop, summarizeArgs(args), elapsed, ok, errCode)).catch(() => {});
              }
            } catch {
              // Never break UI due to telemetry
            }
          }
        };
        try {
          const result = value.apply(target, args);
          if (result && typeof (result as Promise<unknown>).then === 'function') {
            return (result as Promise<ApiResponse<unknown>>).then(
              (res) => {
                const failed = Boolean(res && typeof res === 'object' && !res.ok && res.error);
                report(!failed, failed ? String(res.error?.code || 'ERR') : '');
                return res;
              },
              (err) => {
                report(false, 'RPC_THROW');
                throw err;
              },
            );
          }
          report(true, '');
          return result;
        } catch (err) {
          report(false, 'RPC_THROW');
          throw err;
        }
      };
    },
  });
  return cachedProxySvc;
}

export const Backend = {
  getBootstrapState: () => getService().GetBootstrapState(),
  refreshSystemTheme: () => getService().RefreshSystemTheme(),
  updateSettings: (next: GlobalSettings) => getService().UpdateSettings(next),
  resetSettings: () => getService().ResetSettings(),
  factoryReset: (confirmation: string) => getService().FactoryReset(confirmation),
  setLayerOverrides: (scheme: LayerOverrides | null, project: LayerOverrides | null) =>
    getService().SetLayerOverrides(scheme, project),
  queryAppLogs: (filter: LogFilter) => getService().QueryAppLogs(filter),
  exportAppLogsDialog: (filter: LogFilter) => getService().ExportAppLogsDialog(filter),
  pickDirectoryDialog: (title: string, currentPath: string) => getService().PickDirectoryDialog(title, currentPath),
  openLogDirectory: () => getService().OpenLogDirectory(),
  openDirectory: (dirPath: string) => getService().OpenDirectory(dirPath),
  openExistingDirectory: (dirPath: string) => getService().OpenExistingDirectory(dirPath),
  queryDiskSpace: (dirPath: string) => getService().QueryDiskSpace(dirPath),
  getTasks: () => getService().GetTasks(),
  cancelTask: (taskId: string) => getService().CancelTask(taskId),
  runFoundationSelfCheck: () => getService().RunFoundationSelfCheck(),
  pickImageToolFile: (tool: boolean) => getService().PickImageToolFile(tool),
  pickImageFilesMulti: () => getService().PickImageFilesMulti(),
  inspectPartitionImageQuick: (source: string) => getService().InspectPartitionImageQuick(source),
  unpackPartitionsBatch: (sources: string[], outputRoot: string) =>
    getService().UnpackPartitionsBatch(sources, outputRoot),
  pickFastbootArchive: () => getService().PickFastbootArchive(),
  pickCompareArchive: () => getService().PickCompareArchive(),
  firmwareHashes: (action: string, payload: string) => getService().FirmwareHashes(action, payload),
  exportFirmwareHashes: (dir: string) => getService().ExportFirmwareHashes(dir),
  browsePartition: (source: string, dir: string, leaf: string, page: number) =>
    getService().BrowsePartition(source, dir, leaf, page),
  compareFirmware: (mode: string, left: string, right: string) => getService().CompareFirmware(mode, left, right),
  previewFastboot: (source: string) => getService().PreviewFastboot(source),
  inspectPartitionAVB: (source: string) => getService().InspectPartitionAVB(source),
  inspectVBMetaForSigning: (source: string) => getService().InspectVBMetaForSigning(source),
  pickAVBTrustAnchor: () => getService().PickAVBTrustAnchor(),
  pickAVBSigningKey: () => getService().PickAVBSigningKey(),
  listAVBKeys: () => getService().ListAVBKeys(),
  saveAVBKey: (key: AVBSigningKey) => getService().SaveAVBKey(key.path, key.sha256),
  removeAVBKey: (sha256: string) => getService().RemoveAVBKey(sha256),
  signStandaloneVBMeta: (source: string, key: AVBSigningKey, output: string) =>
    getService().SignStandaloneVBMeta(source, key.path, key.sha256, output),
  signStandaloneVBMetaWithFlags: (source: string, key: AVBSigningKey, flags: number, output: string) =>
    getService().SignStandaloneVBMetaWithFlags(source, key.path, key.sha256, flags, output),
  signPartitionAVBSparseFooter: (source: string, payload: string, key: AVBSigningKey, output: string) =>
    getService().SignPartitionAVBSparseFooter(source, payload, key.path, key.sha256, output),
  signPartitionAVBHashFooter: (source: string, payload: string, key: AVBSigningKey, output: string) =>
    getService().SignPartitionAVBHashFooter(source, payload, key.path, key.sha256, output),
  updateVBMetaChainKey: (
    source: string,
    partition: string,
    child: string,
    sha: string,
    key: AVBSigningKey,
    output: string,
  ) => getService().UpdateVBMetaChainKey(source, partition, child, sha, key.path, key.sha256, output),
  updateVBMetaPartitionHash: (
    source: string,
    partition: string,
    replacement: string,
    key: AVBSigningKey,
    output: string,
  ) => getService().UpdateVBMetaPartitionHash(source, partition, replacement, key.path, key.sha256, output),
  checkFastbootTrust: (previewId: string, selected: AVBTrustAnchor) =>
    getService().CheckFastbootTrust(previewId, selected),
  auditFastbootHashes: (previewId: string, scratch: string, selected: AVBTrustAnchor | null) =>
    getService().AuditFastbootHashesWithTrust(previewId, scratch, selected),
  auditFastbootFactoryChecksums: (previewId: string) => getService().AuditFastbootFactoryChecksums(previewId),
  extractFastbootImage: (previewId: string, member: string, outputRoot: string) =>
    getService().ExtractFastbootImage(previewId, member, outputRoot),
  importFastbootProject: (previewId: string, members: string[], outputRoot: string) =>
    getService().ImportFastbootProject(previewId, members, outputRoot),
  listFastbootProjects: () => getService().ListFastbootProjects(),
  openFastbootProject: (id: string) => getService().OpenFastbootProject(id),
  previewFastbootProject: (id: string) => getService().PreviewFastbootProject(id),
  runFastbootProjectAudit: (id: string, selected: AVBTrustAnchor | null) =>
    getService().RunFastbootProjectAudit(id, selected),
  getFastbootProjectBaseline: (id: string) => getService().GetFastbootProjectBaseline(id),
  signFastbootChainRepair: (
    previewId: string,
    replacements: FastbootReplacement[],
    member: string,
    vbmetaMember: string,
    key: AVBSigningKey,
    output: string,
    anchor: string,
  ) =>
    getService().SignFastbootChainRepair(
      previewId,
      replacements,
      member,
      vbmetaMember,
      key.path,
      key.sha256,
      output,
      anchor,
    ),
  signFastbootHashRepair: (
    previewId: string,
    replacements: FastbootReplacement[],
    member: string,
    vbmetaMember: string,
    key: AVBSigningKey,
    outputRoot: string,
  ) =>
    getService().SignFastbootHashRepair(
      previewId,
      replacements,
      member,
      vbmetaMember,
      key.path,
      key.sha256,
      outputRoot,
    ),
  signFastbootFlagsRepair: (
    previewId: string,
    replacements: FastbootReplacement[],
    vbmetaMember: string,
    flags: number,
    key: AVBSigningKey,
    outputRoot: string,
  ) =>
    getService().SignFastbootFlagsRepair(
      previewId,
      replacements,
      vbmetaMember,
      flags,
      key.path,
      key.sha256,
      outputRoot,
    ),
  repackFastboot: (
    previewId: string,
    replacements: FastbootReplacement[],
    outputRoot: string,
    selected: AVBTrustAnchor | null,
  ) => getService().RepackFastbootWithTrust(previewId, replacements, outputRoot, selected),
  exportFastbootScriptPackage: (
    previewId: string,
    replacements: FastbootReplacement[],
    outputRoot: string,
    selected: AVBTrustAnchor | null,
  ) => getService().ExportFastbootScriptPackage(previewId, replacements, outputRoot, selected),
  runErofsExperiment: (source: string, tarTool: string, sample: boolean) =>
    getService().RunErofsExperiment(source, tarTool, sample),
  unpackPartition: (source: string, outputRoot: string) => getService().UnpackPartitionTo(source, outputRoot),
  scanCompositeImage: (source: string) => getService().ScanCompositeImage(source),
  extractCompositeSegment: (scanId: string, index: number, outputRoot: string) =>
    getService().ExtractCompositeSegment(scanId, index, outputRoot),
  extractCompositeSegments: (scanId: string, indices: number[], outputRoot: string) =>
    getService().ExtractCompositeSegments(scanId, indices, outputRoot),
  replaceCompositeSegment: (scanId: string, index: number, replacement: string, outputRoot: string) =>
    getService().ReplaceCompositeSegment(scanId, index, replacement, outputRoot),
  repackExt4: (workTree: string) => getService().RepackExt4(workTree),
  repackExt4WithOptions: (req: Ext4RepackOptions) => getService().RepackExt4WithOptions(req),
  repackErofs: (workTree: string) => getService().RepackErofs(workTree),
  repackErofsWithOptions: (req: ErofsRepackOptions) => getService().RepackErofsWithOptions(req),
  previewSuper: (source: string, slot: number) => getService().PreviewSuper(source, slot),
  extractSuperPartition: (previewId: string, name: string) => getService().ExtractSuperPartition(previewId, name),
  extractSuperPartitionsBatch: (previewId: string, names: string[], outputRoot: string) =>
    getService().ExtractSuperPartitionsBatch(previewId, names, outputRoot),
  repackSuper: (previewId: string, name = '', replacement = '') =>
    getService().RepackSuper(previewId, name, replacement),
  repackSuperWithOptions: (
    previewId: string,
    replacements: SuperReplacementItem[],
    sparseMode: string,
    allowResize: boolean,
    outputRoot: string,
  ) => getService().RepackSuperWithOptions(previewId, replacements, sparseMode, allowResize, outputRoot),
  unpackBootImage: (imagePath: string, outputRoot: string) => getService().UnpackBootImage(imagePath, outputRoot),
  unpackBootImageWithEngine: (imagePath: string, outputRoot: string, engine: string) =>
    getService().UnpackBootImageWithEngine(imagePath, outputRoot, engine),
  repackBootImage: (req: BootRepackDirRequest) => getService().RepackBootImage(req),
  listBootWorkDirs: () => getService().ListBootWorkDirs(),
  listPropFiles: (workTree: string) => getService().ListPropFiles(workTree),
  pickPropFile: (workTree: string) => getService().PickPropFile(workTree),
  readProp: (workTree: string, file: string) => getService().ReadProp(workTree, file),
  editProp: (workTree: string, file: string, expected: string, edit: PropEdit) =>
    getService().EditProp(workTree, file, expected, edit),
  restoreProp: (workTree: string, file: string, expected: string, revision: number) =>
    getService().RestoreProp(workTree, file, expected, revision),
  exportPropHistory: (workTree: string, file: string) => getService().ExportPropHistory(workTree, file),
  exportExt4Layout: (workTree: string, file: string, expected: string, source: string) =>
    getService().ExportExt4Layout(workTree, file, expected, source),
  getSchemeCatalogMeta: () => getService().GetSchemeCatalogMeta(),
  listSchemes: () => getService().ListSchemes(),
  validateSchemeYAML: (rawYAML: string) => getService().ValidateSchemeYAML(rawYAML),
  formatSchemeDocumentYAML: (doc: SchemeDocument) => getService().FormatSchemeDocumentYAML(doc),
  saveUserSchemeYAML: (id: string, rawYAML: string) => getService().SaveUserSchemeYAML(id, rawYAML),
  saveUserSchemeDocument: (id: string, doc: SchemeDocument) => getService().SaveUserSchemeDocument(id, doc),
  cloneBuiltinScheme: (builtinID: string, customName: string) => getService().CloneBuiltinScheme(builtinID, customName),
  deleteUserScheme: (id: string) => getService().DeleteUserScheme(id),
  activateScheme: (id: string) => getService().ActivateScheme(id),
  importSchemeDialog: () => getService().ImportSchemeDialog(),
  exportSchemeDialog: (id: string) => getService().ExportSchemeDialog(id),
  dryRunScheme: (rawYAML: string, input: SchemeDryRunInput) => getService().DryRunScheme(rawYAML, input),
  matchSchemes: (input: SchemeMatchInput) => getService().MatchSchemes(input),
  pickSchemeInputFile: () => getService().PickSchemeInputFile(),
  runSchemePipeline: (req: SchemeRunRequest) => getService().RunSchemePipeline(req),
  inspectSchemeRunCommands: (schemeID: string, rawYAML: string) =>
    getService().InspectSchemeRunCommands(schemeID, rawYAML),
  inspectROMIdentifier: (input: string) => getService().InspectROMIdentifier(input),
  previewOutputNameTemplate: (template: string, sampleInput = '', format = 'tgz') =>
    getService().PreviewOutputNameTemplate(template, sampleInput, format),
  listWorkspaceStorage: () => getService().ListWorkspaceStorage(),
  deleteWorkspaceItem: (targetPath: string) => getService().DeleteWorkspaceItem(targetPath),
  scanDebloatApps: (workTree: string) => getService().ScanDebloatApps(workTree),
  exportDebloatChecklist: (workTree: string, mode: 'remove' | 'module', relPaths: string[]) =>
    getService().ExportDebloatChecklist(workTree, mode, relPaths),
  buildDebloatModule: (workTree: string, relPaths: string[], outputRoot: string) =>
    getService().BuildDebloatModule(workTree, relPaths, outputRoot),
  applyDebloatRemove: (workTree: string, relPaths: string[], confirmed: boolean) =>
    getService().ApplyDebloatRemove(workTree, relPaths, confirmed),
  listDebloatPresets: () => getService().ListDebloatPresets(),
  saveDebloatPreset: (preset: DebloatPreset) => getService().SaveDebloatPreset(preset),
  deleteDebloatPreset: (id: string) => getService().DeleteDebloatPreset(id),
  importDebloatPresetDialog: () => getService().ImportDebloatPresetDialog(),
  exportDebloatPresetDialog: (id: string) => getService().ExportDebloatPresetDialog(id),
  listRecipes: () => getService().ListRecipes(),
  captureProjectRecipe: (req: RecipeCaptureRequest) => getService().CaptureProjectRecipe(req),
  saveRecipeYAML: (id: string, rawYAML: string) => getService().SaveRecipeYAML(id, rawYAML),
  deleteRecipe: (id: string) => getService().DeleteRecipe(id),
  importRecipeDialog: () => getService().ImportRecipeDialog(),
  exportRecipeDialog: (id: string) => getService().ExportRecipeDialog(id),
  checkRecipeCompatibility: (id: string, targetWorkTree: string) =>
    getService().CheckRecipeCompatibility(id, targetWorkTree),
  replayRecipe: (id: string, targetWorkTree: string, outputRoot: string, confirmRemove: boolean) =>
    getService().ReplayRecipe(id, targetWorkTree, outputRoot, confirmRemove),
  listPartitionWorkTrees: () => getService().ListPartitionWorkTrees(),
  replayRecipeBatch: (id: string, targetWorkTrees: string[], outputRoot: string, confirmRemove: boolean) =>
    getService().ReplayRecipeBatch(id, targetWorkTrees, outputRoot, confirmRemove),
  listPlugins: () => getService().ListPlugins(),
  openPluginsDirectory: () => getService().OpenPluginsDirectory(),
  pickPluginInputFile: () => getService().PickPluginInputFile(),
  runPluginTask: (req: PluginRunRequest) => getService().RunPluginTask(req),
  pickBootImageFile: () => getService().PickBootImageFile(),
  pickRootPayloadFile: (title = '') => getService().PickRootPayloadFile(title),
  inspectBootImage: (imagePath: string) => getService().InspectBootImage(imagePath),
  runRootInjection: (req: RootInjectAppRequest) => getService().RunRootInjection(req),
  pickSemanticFile: (kind: 'bootanim' | 'font' | 'gapps' | 'image') => getService().PickSemanticFile(kind),
  scanWorkTreeResources: (workTree: string) => getService().ScanWorkTreeResources(workTree),
  replaceWorkTreeBootAnimation: (workTree: string, targetRelPath: string, zipPath: string, enforceStore: boolean) =>
    getService().ReplaceWorkTreeBootAnimation(workTree, targetRelPath, zipPath, enforceStore),
  replaceWorkTreeFont: (workTree: string, targetRelPath: string, fontPath: string) =>
    getService().ReplaceWorkTreeFont(workTree, targetRelPath, fontPath),
  replaceWorkTreeImage: (workTree: string, targetRelPath: string, imgPath: string) =>
    getService().ReplaceWorkTreeImage(workTree, targetRelPath, imgPath),
  inspectGAppsPackage: (zipPath: string) => getService().InspectGAppsPackage(zipPath),
  applyGAppsPackage: (workTree: string, zipPath: string, mode: 'module' | 'inject', outputRoot: string) =>
    getService().ApplyGAppsPackage(workTree, zipPath, mode, outputRoot),
  stripRedundantOdex: (workTree: string, relPaths: string[]) => getService().StripRedundantOdex(workTree, relPaths),
  pickPayloadFile: () => getService().PickPayloadFile(),
  pickXZBinary: () => getService().PickXZBinary(),
  pickPayloadPartitionImages: () => getService().PickPayloadPartitionImages(),
  inspectPayload: (path: string) => getService().InspectPayload(path),
  extractPayloadPartitions: (inputPath: string, partitions: string[], outputRoot: string, xzToolPath = '') =>
    getService().ExtractPayloadPartitions(inputPath, partitions, outputRoot, xzToolPath),
  extractPayloadPartitionsAllowIncremental: (
    inputPath: string,
    partitions: string[],
    outputRoot: string,
    xzToolPath = '',
    allowIncremental = false,
  ) =>
    getService().ExtractPayloadPartitionsAllowIncremental(
      inputPath,
      partitions,
      outputRoot,
      xzToolPath,
      allowIncremental,
    ),
  generatePayloadStructure: (partitionPaths: string[], outputRoot: string) =>
    getService().GeneratePayloadStructure(partitionPaths, outputRoot),
  listADBDevices: (backend: string, adbPath: string, serverAddr: string) =>
    getService().ListADBDevices(backend, adbPath, serverAddr),
  pairADBWireless: (backend: string, adbPath: string, serverAddr: string, addr: string, code: string) =>
    getService().PairADBWireless(backend, adbPath, serverAddr, addr, code),
  connectADBWireless: (backend: string, adbPath: string, serverAddr: string, addr: string) =>
    getService().ConnectADBWireless(backend, adbPath, serverAddr, addr),
  getADBDeviceInfo: (backend: string, adbPath: string, serverAddr: string, serial: string) =>
    getService().GetADBDeviceInfo(backend, adbPath, serverAddr, serial),
  exportDeviceInfoDialog: (info: ADBDeviceInfo) => getService().ExportDeviceInfoDialog(info),
  startDeviceLogCapture: (backend: string, adbPath: string, serverAddr: string, serial: string, filterSpec: string) =>
    getService().StartDeviceLogCapture(backend, adbPath, serverAddr, serial, filterSpec),
  stopDeviceLogCapture: () => getService().StopDeviceLogCapture(),
  getDeviceLogStatus: () => getService().GetDeviceLogStatus(),
  loadDeviceLogFileDialog: () => getService().LoadDeviceLogFileDialog(),
  analyzeCurrentDeviceLogs: () => getService().AnalyzeCurrentDeviceLogs(),
  extractSELinuxRulesFromDeviceLogs: () => getService().ExtractSELinuxRulesFromDeviceLogs(),
  exportSELinuxRulesDialog: () => getService().ExportSELinuxRulesDialog(),
  inspectCompareFileDiff: (mode: string, left: string, right: string, relPath: string) =>
    getService().InspectCompareFileDiff(mode, left, right, relPath),
  listForceADBPresets: () => getService().ListForceADBPresets(),
  applyForceADB: (req: ForceADBApplyRequest) => getService().ApplyForceADB(req),
  diagnoseDeviceForceADB: (backend: string, adbPath: string, serverAddr: string, serial: string) =>
    getService().DiagnoseDeviceForceADB(backend, adbPath, serverAddr, serial),
  exportDeviceLogsDialog: (translated: boolean) => getService().ExportDeviceLogsDialog(translated),
  exportFilteredDeviceLogsDialog: (filter: LogFilter) => getService().ExportFilteredDeviceLogsDialog(filter),
  openDeviceLogDirectory: () => getService().OpenDeviceLogDirectory(),
  getLogDictionary: () => getService().GetLogDictionary(),
  saveLogDictionary: (entries: LogDictEntry[]) => getService().SaveLogDictionary(entries),
  resetLogDictionary: () => getService().ResetLogDictionary(),
  mergeBuiltinLogDictionary: () => getService().MergeBuiltinLogDictionary(),
  retranslateCurrentDeviceLogs: () => getService().RetranslateCurrentDeviceLogs(),
  previewLogTranslation: (sampleLine: string) => getService().PreviewLogTranslation(sampleLine),
  importLogDictionaryDialog: () => getService().ImportLogDictionaryDialog(),
  exportLogDictionaryDialog: () => getService().ExportLogDictionaryDialog(),
  listTaskCheckpoints: () => getService().ListTaskCheckpoints(),
  resumeTaskCheckpoint: (id: string) => getService().ResumeTaskCheckpoint(id),
  deleteTaskCheckpoint: (id: string) => getService().DeleteTaskCheckpoint(id),
  clearCompletedCheckpoints: () => getService().ClearCompletedCheckpoints(),
  getProjectAuditEntries: () => getService().GetProjectAuditEntries(),
  exportProjectAuditDialog: () => getService().ExportProjectAuditDialog(),
  exportProjectAuditFilteredDialog: (filter: LogFilter) => getService().ExportProjectAuditFilteredDialog(filter),

  // Wave 2 Bindings
  inspectDroppedPath: (path: string) => getService().InspectDroppedPath(path),
  diffWorkTreeForModule: (workTree: string) => getService().DiffWorkTreeForModule(workTree),
  buildUniversalModuleZIP: (req: UniversalModuleRequest) => getService().BuildUniversalModuleZIP(req),
  inspectVendorBoot: (imagePath: string) => getService().InspectVendorBoot(imagePath),
  unpackVendorBoot: (imagePath: string, outputRoot: string) => getService().UnpackVendorBoot(imagePath, outputRoot),
  unpackVendorBootWithEngine: (imagePath: string, outputRoot: string, engine: string) =>
    getService().UnpackVendorBootWithEngine(imagePath, outputRoot, engine),
  repackVendorBoot: (workDir: string, opts: VendorBootRepackOptions, outputRoot: string) =>
    getService().RepackVendorBoot(workDir, opts, outputRoot),
  listVendorBootWorkDirs: () => getService().ListVendorBootWorkDirs(),
  scanFstabInDir: (rootDir: string) => getService().ScanFstabInDir(rootDir),
  patchFstabInDir: (rootDir: string, relPath: string, opts: FstabPatchOptions) =>
    getService().PatchFstabInDir(rootDir, relPath, opts),
  pickSdatFile: (title = '') => getService().PickSdatFile(title),
  pickBrotliBinary: () => getService().PickBrotliBinary(),
  inspectCompanionTransferList: (dataPath: string) => getService().InspectCompanionTransferList(dataPath),
  inspectSdatTransferList: (transferListPath: string) => getService().InspectSdatTransferList(transferListPath),
  inspectZipSdatPartitions: (zipPath: string) => getService().InspectZipSdatPartitions(zipPath),
  runSdatToImg: (req: SdatToImgRequest, outputRoot: string) => getService().RunSdatToImg(req, outputRoot),
  runImgToSdat: (req: ImgToSdatRequest, outputRoot: string) => getService().RunImgToSdat(req, outputRoot),
  inspectF2FSImage: (imagePath: string) => getService().InspectF2FSImage(imagePath),
  extractF2FSImage: (imagePath: string, outputRoot: string) => getService().ExtractF2FSImage(imagePath, outputRoot),
  convertPartitionFilesystem: (
    workTree: string,
    targetFS: string,
    ext4Req: Ext4RepackRequest,
    erofsReq: ErofsRepackRequest,
  ) => getService().ConvertPartitionFilesystem(workTree, targetFS, ext4Req, erofsReq),
  inspectRemotePayloadURL: (rawURL: string) => getService().InspectRemotePayloadURL(rawURL),
  extractRemotePayloadPartitions: (req: RemoteExtractRequest, outputRoot: string) =>
    getService().ExtractRemotePayloadPartitions(req, outputRoot),
  auditADBInstalledPackages: (backend: string, serverAddr: string, adbPath: string, serial: string) =>
    getService().AuditADBInstalledPackages(backend, serverAddr, adbPath, serial),
  buildModuleFromADBPackageAudit: (replacePaths: string[], moduleName: string, outputRoot: string) =>
    getService().BuildModuleFromADBPackageAudit(replacePaths, moduleName, outputRoot),

  // Pillar 3 & Pillar 4 Bindings
  logFrontendDiagnostic: (
    level: string,
    tag: string,
    caller: string,
    message: string,
    detail: string,
    durationMs = 0,
  ): Promise<ApiResponse<boolean>> => {
    const fn = window.go?.app?.Service?.LogFrontendDiagnostic;
    if (typeof fn !== 'function') {
      return Promise.resolve({ ok: false, data: false });
    }
    return Promise.resolve(fn.call(window.go!.app!.Service, level, tag, caller, message, detail, durationMs)).catch(
      () => ({
        ok: false,
        data: false,
      }),
    );
  },
  setLogLevelQuick: (level: string) => getService().SetLogLevelQuick(level),
  previewDiagnosticBundle: (filter: LogFilter) => getService().PreviewDiagnosticBundle(filter),
  exportDiagnosticBundleDialog: (filter: LogFilter) => getService().ExportDiagnosticBundleDialog(filter),
  checkForUpdates: () => getService().CheckForUpdates(),
  downloadUpdate: (req: DownloadUpdateRequest) => getService().DownloadUpdate(req),
  getStagedUpdate: () => getService().GetStagedUpdate(),
  applyStagedUpdate: () => getService().ApplyStagedUpdate(),
  openExternalURL: (rawURL: string) => getService().OpenExternalURL(rawURL),
  openAppDirectory: () => getService().OpenAppDirectory(),
  exportSettingsMigrationPackDialog: () => getService().ExportSettingsMigrationPackDialog(),
  importSettingsMigrationPackDialog: () => getService().ImportSettingsMigrationPackDialog(),
  inspectDataCleanup: () => getService().InspectDataCleanup(),
  runDataCleanup: (retentionDays = 7, keepLatest = 10) => getService().RunDataCleanup(retentionDays, keepLatest),
  getPortingCatalog: () => getService().GetPortingCatalog(),
  listPortingBoards: () => getService().ListPortingBoards(),
  getPortingBoard: (id: string) => getService().GetPortingBoard(id),
  createPortingBoard: (name: string, portType: string) => getService().CreatePortingBoard(name, portType),
  savePortingBoard: (board: PortingBoard) => getService().SavePortingBoard(board),
  deletePortingBoard: (id: string, revision: number, generation: string) =>
    getService().DeletePortingBoard(id, revision, generation),
  pickPortingInputFile: (kind: string) => getService().PickPortingInputFile(kind),
  inspectPortingInput: (sourcePath: string, role: string) => getService().InspectPortingInput(sourcePath, role),
  unpackPortingInput: (sourcePath: string, role: string) => getService().UnpackPortingInput(sourcePath, role),
  unpackPortingInputAllowIncremental: (sourcePath: string, role: string, allowIncremental: boolean) =>
    getService().UnpackPortingInputAllowIncremental(sourcePath, role, allowIncremental),
  analyzePortingPartitions: (donorPath: string, basePath: string, gsiPath: string, portType: string) =>
    getService().AnalyzePortingPartitions(donorPath, basePath, gsiPath, portType),
  analyzePortingProps: (donorRoot: string, baseRoot: string) => getService().AnalyzePortingProps(donorRoot, baseRoot),
  analyzePortingFeatures: (donorRoot: string, baseRoot: string) =>
    getService().AnalyzePortingFeatures(donorRoot, baseRoot),
  validatePortingBoard: (boardID: string) => getService().ValidatePortingBoard(boardID),
  runPortingCard: (boardID: string, cardID: string) => getService().RunPortingCard(boardID, cardID),
  runPortingBoard: (boardID: string, startFromCardID = '') => getService().RunPortingBoard(boardID, startFromCardID),
  listPortingSnapshots: (boardID: string) => getService().ListPortingSnapshots(boardID),
  rollbackPortingSnapshot: (boardID: string, snapshotID: string) =>
    getService().RollbackPortingSnapshot(boardID, snapshotID),
  rollbackPortingSingleFile: (boardID: string, snapshotID: string, targetPath: string) =>
    getService().RollbackPortingSingleFile(boardID, snapshotID, targetPath),
  scanPortingVintf: (donorRoot: string, baseRoot: string) => getService().ScanPortingVintf(donorRoot, baseRoot),
  scanPortingFstab: (rootDir: string) => getService().ScanPortingFstab(rootDir),
  createPortingBoardFromTemplate: (templateType: string, name = '') =>
    getService().CreatePortingBoardFromTemplate(templateType, name),
  exportPortingRecipe: (boardID: string, author = '', changeSummary = '') =>
    getService().ExportPortingRecipe(boardID, author, changeSummary),
  exportPortingRecipeFileDialog: (boardID: string, author = '', changeSummary = '') =>
    getService().ExportPortingRecipeFileDialog(boardID, author, changeSummary),
  exportPortingSingleCard: (boardID: string, cardID: string, author = '') =>
    getService().ExportPortingSingleCard(boardID, cardID, author),
  pickPortingRecipeFile: () => getService().PickPortingRecipeFile(),
  previewPortingRecipeImport: (currentBoardID: string, rawText: string) =>
    getService().PreviewPortingRecipeImport(currentBoardID, rawText),
  importPortingRecipeAsBoard: (rawText: string) => getService().ImportPortingRecipeAsBoard(rawText),
  importPortingSingleCard: (boardID: string, rawText: string, targetCol = '') =>
    getService().ImportPortingSingleCard(boardID, rawText, targetCol),
  generatePortingReleaseNotes: (boardID: string, cardID: string) =>
    getService().GeneratePortingReleaseNotes(boardID, cardID),
  unpackFastbootSelection: (previewId: string, members: string[], penetrateSuper: boolean, outputRoot: string) =>
    getService().UnpackFastbootSelection(previewId, members, penetrateSuper, outputRoot),
  unpackFastbootProjectBatch: (projectId: string, penetrateSuper: boolean) =>
    getService().UnpackFastbootProjectBatch(projectId, penetrateSuper),
  extractAndUnpackPayload: (
    inputPath: string,
    partitions: string[],
    outputRoot: string,
    xzToolPath: string,
    penetrateSuper: boolean,
  ) => getService().ExtractAndUnpackPayload(inputPath, partitions, outputRoot, xzToolPath, penetrateSuper),
  extractAndUnpackPayloadAllowIncremental: (
    inputPath: string,
    partitions: string[],
    outputRoot: string,
    xzToolPath: string,
    penetrateSuper: boolean,
    allowIncremental: boolean,
  ) =>
    getService().ExtractAndUnpackPayloadAllowIncremental(
      inputPath,
      partitions,
      outputRoot,
      xzToolPath,
      penetrateSuper,
      allowIncremental,
    ),
  extractAndUnpackRemotePayload: (req: RemoteExtractRequest, outputRoot: string, penetrateSuper: boolean) =>
    getService().ExtractAndUnpackRemotePayload(req, outputRoot, penetrateSuper),
  smartUnpackImages: (sources: string[], penetrateSuper: boolean, outputRoot: string) =>
    getService().SmartUnpackImages(sources, penetrateSuper, outputRoot),
  runSdatZipBatch: (
    zipPath: string,
    partitions: string[],
    brotliToolPath: string,
    autoUnpack: boolean,
    outputRoot: string,
  ) => getService().RunSdatZipBatch(zipPath, partitions, brotliToolPath, autoUnpack, outputRoot),

  // v2.0.0 Complementary Addon Methods
  exportCompareDiffToModule: (
    mode: string,
    left: string,
    right: string,
    selectedPaths: string[],
    outputDir: string,
    moduleName: string,
  ) => getService().ExportCompareDiffToModule(mode, left, right, selectedPaths, outputDir, moduleName),
  buildComparePortingRules: (mode: string, left: string, right: string, selectedPaths: string[]) =>
    getService().BuildComparePortingRules(mode, left, right, selectedPaths),
  runWorkTreeSlimAndRepack: (workTree: string, relPaths: string[]) =>
    getService().RunWorkTreeSlimAndRepack(workTree, relPaths),
  exportPayloadManifestDialog: (inputPath: string) => getService().ExportPayloadManifestDialog(inputPath),
  simulateSuperFit: (repackedImgPath: string, partitionName: string, superPath: string) =>
    getService().SimulateSuperFit(repackedImgPath, partitionName, superPath),
  autoFixCrossFSFstab: (fstabRootDir: string, partitionName: string, targetFS: string, apply: boolean) =>
    getService().AutoFixCrossFSFstab(fstabRootDir, partitionName, targetFS, apply),
  diffWorkTreeExternalChanges: (workTree: string) => getService().DiffWorkTreeExternalChanges(workTree),
  inspectBootModules: (workDir: string, kernelBanner: string) => getService().InspectBootModules(workDir, kernelBanner),
  pickDTBOFile: () => getService().PickDTBOFile(),
  inspectDTBOImage: (imagePath: string) => getService().InspectDTBOImage(imagePath),
  checkDebloatDependencies: (workTree: string, selectedRelPaths: string[]) =>
    getService().CheckDebloatDependencies(workTree, selectedRelPaths),
  listPropQuickPresets: () => getService().ListPropQuickPresets(),
  pickBootAnimSources: () => getService().PickBootAnimSources(),
  buildBootAnimationZIP: (req: BootAnimBuildRequest) => getService().BuildBootAnimationZIP(req),
  previewUniversalModuleTree: (req: UniversalModuleRequest) => getService().PreviewUniversalModuleTree(req),
  scanWorkTreeDebugFlags: (workTree: string) => getService().ScanWorkTreeDebugFlags(workTree),
  cleanWorkTreeDebugFlags: (workTree: string) => getService().CleanWorkTreeDebugFlags(workTree),
  runPreFlashHealthAudit: (req: PreFlashAuditRequest) => getService().RunPreFlashHealthAudit(req),
  checkAVBPartitionSizeGuard: (originalImgPath: string, replacementImgPath: string) =>
    getService().CheckAVBPartitionSizeGuard(originalImgPath, replacementImgPath),
  runBatchAVBChainSign: (
    vbmetaPath: string,
    updates: BatchAVBPartitionUpdate[],
    keyPath: string,
    keySHA256: string,
    outputRoot: string,
  ) => getService().RunBatchAVBChainSign(vbmetaPath, updates, keyPath, keySHA256, outputRoot),
  exportRedactedHelpBundleDialog: (info: ADBDeviceInfo | null) => getService().ExportRedactedHelpBundleDialog(info),
  pullDeviceConfigForDiff: (backend: string, adbPath: string, serverAddr: string, serial: string, remotePath: string) =>
    getService().PullDeviceConfigForDiff(backend, adbPath, serverAddr, serial, remotePath),
  listSavedWirelessADB: () => getService().ListSavedWirelessADB(),
  saveWirelessADB: (addr: string, label: string) => getService().SaveWirelessADB(addr, label),
  deleteWirelessADB: (addr: string) => getService().DeleteWirelessADB(addr),
  checkPortingELFDependencies: (targetRoot: string, donorRoot: string, specificRelPaths: string[]) =>
    getService().CheckPortingELFDependencies(targetRoot, donorRoot, specificRelPaths),
  cancelPortingRun: (boardID: string) => getService().CancelPortingRun(boardID),
  buildBoardAutoReleaseAudit: (boardID: string) => getService().BuildBoardAutoReleaseAudit(boardID),
  clonePortingBoard: (boardID: string, newName: string) => getService().ClonePortingBoard(boardID, newName),
  recommendForDroppedPath: (targetPath: string) => getService().RecommendForDroppedPath(targetPath),
  pickMultipleSchemeInputs: () => getService().PickMultipleSchemeInputs(),
  runSchemeBatchFolders: (schemeID: string, inputPaths: string[], outputRoot: string) =>
    getService().RunSchemeBatchFolders(schemeID, inputPaths, outputRoot),
  runSchemeBatchFoldersConfirmed: (
    schemeID: string,
    inputPaths: string[],
    outputRoot: string,
    confirmRunCommand: boolean,
    approvedCommandHashes: string[] = [],
  ) =>
    getService().RunSchemeBatchFoldersConfirmed(
      schemeID,
      inputPaths,
      outputRoot,
      confirmRunCommand,
      approvedCommandHashes,
    ),
  archiveWorkspaceWorkTrees: (targetPaths: string[]) => getService().ArchiveWorkspaceWorkTrees(targetPaths),
  listRecentFiles: () => getService().ListRecentFiles(),
  recordRecentFile: (kind: string, filePath: string) => getService().RecordRecentFile(kind, filePath),
  inspectExternalTools: () => getService().InspectExternalTools(),
  pickExternalToolBinary: (toolName: string) => getService().PickExternalToolBinary(toolName),
  pickAPKFile: (kind: string) => getService().PickAPKFile(kind),
  compileAndSignAPK: (req: APKProcessRequest) => getService().CompileAndSignAPK(req),
  verifyAPKSignature: (apkPath: string) => getService().VerifyAPKSignature(apkPath),
  pickAndParseSELinuxDeniedLogFile: () => getService().PickAndParseSELinuxDeniedLogFile(),
  parseSELinuxDeniedLogText: (rawText: string) => getService().ParseSELinuxDeniedLogText(rawText),
  discoverSELinuxPolicyFiles: (workTreeRoot: string) => getService().DiscoverSELinuxPolicyFiles(workTreeRoot),
  previewSELinuxPolicyPatch: (req: SELinuxPatchRequest) => getService().PreviewSELinuxPolicyPatch(req),
  applySELinuxPolicyPatch: (req: SELinuxPatchRequest) => getService().ApplySELinuxPolicyPatch(req),
  verifySELinuxPolicyWithSecilc: (workTreeRoot: string, targetRelPath: string) =>
    getService().VerifySELinuxPolicyWithSecilc(workTreeRoot, targetRelPath),
  listPortingPresets: () => getService().ListPortingPresets(),
  applyPortingPresetsToBoard: (boardID: string, presetIDs: string[]) =>
    getService().ApplyPortingPresetsToBoard(boardID, presetIDs),
  searchPortingWorkTreeFiles: (rootDir: string, fileName: string) =>
    getService().SearchPortingWorkTreeFiles(rootDir, fileName),
  inspectPartitionSharedBlocks: (imagePath: string) => getService().InspectPartitionSharedBlocks(imagePath),
  buildPortingDependencyAutofill: (targetRoot: string, donorRoot: string, specificRelPaths: string[]) =>
    getService().BuildPortingDependencyAutofill(targetRoot, donorRoot, specificRelPaths),
  applyPortingDependencyAutofillToBoard: (
    boardID: string,
    targetRoot: string,
    donorRoot: string,
    specificRelPaths: string[],
  ) => getService().ApplyPortingDependencyAutofillToBoard(boardID, targetRoot, donorRoot, specificRelPaths),

  onFileDropped(cb: (data: DroppedFileAnalysis) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('omniforge:file-dropped', (data) => cb(data as DroppedFileAnalysis));
  },

  onDeviceLogBatch(cb: (entries: LogEntry[]) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('devicelog:batch', (data) => cb(data as LogEntry[]));
  },

  onDeviceLogStatus(cb: (status: DeviceLogStatus) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('devicelog:status', (data) => cb(data as DeviceLogStatus));
  },

  onTaskUpdated(cb: (snap: TaskSnapshot) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('task:updated', (data) => cb(data as TaskSnapshot));
  },

  onAppLogBatch(cb: (entries: LogEntry[]) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('applog:batch', (data) => cb(data as LogEntry[]));
  },

  onSettingsChanged(cb: (state: BootstrapState) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('settings:changed', (data) => cb(data as BootstrapState));
  },

  onPortingUpdated(cb: (board: PortingBoard) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('porting:updated', (data) => cb(data as PortingBoard));
  },

  hideToTray: () => getService().HideToTray(),
  showMainWindow: () => getService().ShowMainWindow(),
  quitApp: (force = false) => getService().QuitApp(force),
  logUserAction: (action: string, target = 'ui', detail = '') => getService().LogUserAction(action, target, detail),
  logUserActionBatch: (events: UserActionEvent[]) => getService().LogUserActionBatch(events),
  previewFeedbackBundle: () => getService().PreviewFeedbackBundle(),
  submitFeedback: (req: FeedbackSubmissionRequest) => getService().SubmitFeedback(req),
  revealFileInExplorer: (filePath: string) => getService().RevealFileInExplorer(filePath),
  runPortingCompatPreflight: (donorPath: string, basePath: string) =>
    getService().RunPortingCompatPreflight(donorPath, basePath),
  runBoardCompatPreflight: (boardID: string) => getService().RunBoardCompatPreflight(boardID),
  analyzePropOverrideChain: (rootDir: string) => getService().AnalyzePropOverrideChain(rootDir),
  previewPropConsistencyAlign: (req: PropAlignRequest) => getService().PreviewPropConsistencyAlign(req),
  applyPropConsistencyAlign: (req: PropAlignRequest) => getService().ApplyPropConsistencyAlign(req),
  evaluateSELinuxEnforcingCandidates: (req: SELinuxEnforcingRequest) =>
    getService().EvaluateSELinuxEnforcingCandidates(req),
  previewSELinuxEnforcingPatch: (req: SELinuxEnforcingRequest) => getService().PreviewSELinuxEnforcingPatch(req),
  applySELinuxEnforcingPatch: (req: SELinuxEnforcingRequest) => getService().ApplySELinuxEnforcingPatch(req),
  previewSELinuxEnforcingSwitch: (workTreeRoot: string) => getService().PreviewSELinuxEnforcingSwitch(workTreeRoot),
  unshareExt4SharedBlocks: (srcImg: string, outImg: string) => getService().UnshareExt4SharedBlocks(srcImg, outImg),
  detectErofsCompressionSupport: (kernelOrBootDir: string, manualAlgo: string) =>
    getService().DetectErofsCompressionSupport(kernelOrBootDir, manualAlgo),
  validateFstabConsistency: (rootDir: string, relPath: string, actualPartitionFS: Record<string, string>) =>
    getService().ValidateFstabConsistency(rootDir, relPath, actualPartitionFS),
  inspectVendorBootBudget: (workDir: string, overrideLimitBytes: number) =>
    getService().InspectVendorBootBudget(workDir, overrideLimitBytes),
  alignPortingVintf: (donorRoot: string, baseRoot: string, fileFilter = '', ifaceFilter = '') =>
    getService().AlignPortingVintf(donorRoot, baseRoot, fileFilter, ifaceFilter),
  previewPortingVintfPatch: (donorRoot: string, baseRoot: string, selections: VintfAlignSelection[]) =>
    getService().PreviewPortingVintfPatch(donorRoot, baseRoot, selections),
  applyPortingVintfPatch: (
    boardID: string,
    cardID: string,
    donorRoot: string,
    baseRoot: string,
    selections: VintfAlignSelection[],
  ) => getService().ApplyPortingVintfPatch(boardID, cardID, donorRoot, baseRoot, selections),
  searchKnowledgeBase: (query: string) => getService().SearchKnowledgeBase(query),
  autofillStructuredReleaseNotes: (boardID: string, outputDir = '') =>
    getService().AutofillStructuredReleaseNotes(boardID, outputDir),
  exportStructuredReleaseNotes: (notes: StructuredReleaseNotes) => getService().ExportStructuredReleaseNotes(notes),
  inspectSchemeRunCommandsDetailed: (schemeID: string, rawYAML: string) =>
    getService().InspectSchemeRunCommandsDetailed(schemeID, rawYAML),
  resumeTaskWithCommandConfirmation: (cpID: string, approvedCommandHashes: string[]) =>
    getService().ResumeTaskWithCommandConfirmation(cpID, approvedCommandHashes),
  generateFlashTemplates: (opts: FlashTemplateOptions) => getService().GenerateFlashTemplates(opts),
  exportTwrpSkeletonZip: (opts: FlashTemplateOptions, destZipPath: string) =>
    getService().ExportTwrpSkeletonZip(opts, destZipPath),

  onCloseRequested(cb: (ev: CloseRequestEvent) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('app:close-requested', (data) => cb(data as CloseRequestEvent));
  },

  onTrayAction(cb: (action: string) => void): () => void {
    if (!window.runtime?.EventsOn) return () => {};
    return window.runtime.EventsOn('tray:action', (data) => cb(String(data ?? '')));
  },
};
