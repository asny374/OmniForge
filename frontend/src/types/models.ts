// Strongly typed DTOs mirroring OmniForge Go application & core models.

export interface PublicError {
  code: string;
  userMessage: string;
  ruleId?: string;
}

export interface ApiResponse<T> {
  ok: boolean;
  data: T;
  error?: PublicError;
}

export type ThemeMode = 'system' | 'light' | 'dark';
export type SeedSource = 'system' | 'custom';
export type ValueSource = 'global' | 'scheme' | 'project';

export interface AppearanceConfig {
  themeMode: ThemeMode;
  seedColorSource: SeedSource;
  customSeedHex: string;
}

export interface RepackDefaults {
  compressionLevel: number;
  outputFormat: 'single_img' | 'fastboot_tgz' | 'fastboot_script';
  verifyAfterRepack: boolean;
}

export interface LoggingConfig {
  level: 'DEBUG' | 'INFO' | 'WARN' | 'ERROR';
  logDir: string;
  maxSizeMB: number;
}

export interface PathsConfig {
  projectsDir: string;
  toolsWorkDir: string;
  outputNameTemplate: string;
  magiskbootPath?: string;
  aapt2Path?: string;
  apksignerPath?: string;
  zipalignPath?: string;
  secilcPath?: string;
}

export interface UpdatesConfig {
  checkOnStartup: boolean;
  autoPromptOnNewVersion?: boolean;
  periodicCheckHours?: number;
  skippedVersion?: string;
}

export interface OnboardingConfig {
  completed: boolean;
  completedVersion?: string;
}

export type CloseAction = 'minimize_to_tray' | 'ask' | 'exit';

export interface BehaviorConfig {
  closeAction: CloseAction;
  confirmExitWhenBusy: boolean;
  notifyOnBackgroundTask: boolean;
  showMinimizeTip: boolean;
}

export interface CloseRequestEvent {
  reason: 'close_ask' | 'busy_exit';
  activeTasks: number;
  activeTaskTitles?: string[];
  fromTray?: boolean;
}

export interface GlobalSettings {
  schemaVersion: number;
  appearance: AppearanceConfig;
  repackDefaults: RepackDefaults;
  logging: LoggingConfig;
  paths: PathsConfig;
  updates: UpdatesConfig;
  behavior?: BehaviorConfig;
  onboarding?: OnboardingConfig;
}

export interface UserActionEvent {
  action: string;
  target?: string;
  detail?: string;
}

export interface FeedbackPreview {
  appLogFileCount: number;
  appLogTotalBytes: number;
  ringEntryCount: number;
  userActionCount: number;
  deviceLogFileCount: number;
  deviceLogTotalBytes: number;
  taskCount: number;
  estimatedBundleFiles: string[];
  targetGitHubUrl: string;
  targetEmail: string;
  redactionNote: string;
  redactionHits?: RedactionCounts;
}

export interface FeedbackSMTPConfig {
  host: string;
  port: number;
  username: string;
  password: string;
  fromAddress?: string;
  useTls: boolean;
}

export type FeedbackKind = 'bug' | 'suggestion';
export type FeedbackChannel = 'github' | 'github_api' | 'email_client' | 'email_gmail' | 'email_smtp';

export interface FeedbackSubmissionRequest {
  kind: FeedbackKind;
  channel: FeedbackChannel;
  title: string;
  description: string;
  stepsToReproduce?: string;
  contact?: string;
  includeAllLogs: boolean;
  uploadGist?: boolean;
  githubToken?: string;
  smtpConfig?: FeedbackSMTPConfig;
}

export interface FeedbackSubmissionResult {
  channel: FeedbackChannel;
  kind: FeedbackKind;
  success: boolean;
  summary: string;
  bundleZipPath?: string;
  bundleSizeBytes?: number;
  includedLogFiles: number;
  includedEntries: number;
  userActionEntries: number;
  createdIssueUrl?: string;
  uploadedGistUrl?: string;
  openedUrl?: string;
  clipboardText: string;
  nextSteps?: string[];
}

export interface CompatSuperGroup {
  name: string;
  maxBytes: number;
  usedBytes: number;
  partitions: string[];
}

export interface CompatSourceProfile {
  role: 'donor' | 'base';
  sourcePath: string;
  kind: string;
  model?: string;
  device?: string;
  brand?: string;
  manufacturer?: string;
  androidRelease?: string;
  sdkVersion?: number;
  incremental?: string;
  securityPatch?: string;
  fingerprint?: string;
  kernelVersion?: string;
  isGki: boolean;
  bootHeaderVersion?: number;
  bootAvbProps?: Record<string, string>;
  abType: string;
  dynamicPartitions: boolean;
  superPhysicalBytes?: number;
  superGroups?: CompatSuperGroup[];
  payloadKind: string;
  payloadPartialUpdate?: boolean;
  payloadReasons?: string[];
  erofsAlgos?: string[];
  erofsAlgoSource?: string;
  hasVendorRamdisk: boolean;
  vendorBootVersion?: number;
  fstabLocations?: string[];
  fstabFormats?: string[];
  partitionCount: number;
  fieldSources?: Record<string, string>;
}

export interface CompatCheckItem {
  id: string;
  category: string;
  title: string;
  status: 'pass' | 'warn' | 'fail';
  evidence: string;
  sourceField?: string;
  actionHint?: string;
}

export interface CompatPreflightReport {
  generatedAt: string;
  donor?: CompatSourceProfile;
  base?: CompatSourceProfile;
  summary: { passCount: number; warnCount: number; failCount: number };
  checks: CompatCheckItem[];
  markdown: string;
}

export interface PropSourceEntry {
  partition: string;
  relFile: string;
  line: number;
  value: string;
  rank: number;
}

export interface PropChainItem {
  key: string;
  effectiveValue: string;
  effectivePartition: string;
  effectiveFile: string;
  effectiveLine: number;
  sources: PropSourceEntry[];
  hasConflict: boolean;
  ruleTag?: string;
}

export interface ModelConsistencyItem {
  key: string;
  valuesByPartition: Record<string, string>;
  consistent: boolean;
  uniqueValues: string[];
  ruleTag?: string;
}

export interface PropOverrideChainReport {
  rootDir: string;
  filesScanned: string[];
  totalKeys: number;
  conflictCount: number;
  items: PropChainItem[];
  modelConsistency: ModelConsistencyItem[];
  consistentAll: boolean;
  markdown: string;
}

export interface PropAlignRequest {
  targetRoot: string;
  donorRoot?: string;
  baseRoot?: string;
  mode: 'base' | 'donor' | 'manual';
  manualValues?: Record<string, string>;
  keys?: string[];
  dryRun?: boolean;
}

export interface PropAlignLineChange {
  key: string;
  line: number;
  oldValue: string;
  newValue: string;
}

export interface PropAlignFileDiff {
  relFile: string;
  changes: PropAlignLineChange[];
  unifiedDiff: string;
}

export interface PropAlignResult {
  dryRun: boolean;
  touchedFiles: number;
  changedKeys: number;
  diffs: PropAlignFileDiff[];
  snapshotDir?: string;
}

export interface SELinuxEvaluatedCandidate {
  id: string;
  sourceContext: string;
  targetContext: string;
  tclass: string;
  permissions: string[];
  occurrences: number;
  group: string;
  risk: string;
  action: 'allow' | 'dontaudit';
  status: 'new' | 'existing' | 'neverallow_conflict' | 'indeterminate';
  statusReason?: string;
  conflictLine?: string;
  conflictFile?: string;
  existingLineNo?: number;
  statement?: string;
}

export interface SELinuxEnforcingRequest {
  workTreeRoot: string;
  targetRelPath: string;
  format?: string;
  rules: Array<{
    id: string;
    sourceContext: string;
    targetContext: string;
    tclass: string;
    permissions: string[];
    occurrences?: number;
    group?: string;
    risk?: string;
  }>;
  selectedIds?: string[];
  actionOverrides?: Record<string, 'allow' | 'dontaudit'>;
  rawAvcText?: string;
}

export interface SELinuxEnforcingPatchPlan {
  workTreeRoot: string;
  targetRelPath: string;
  targetAbsPath: string;
  format: string;
  candidates: SELinuxEvaluatedCandidate[];
  selectedCount: number;
  addedCount: number;
  replacedCount: number;
  skippedExistingCount: number;
  blockedNeverallowCount: number;
  diffText: string;
}

export interface SELinuxEnforcingSession {
  avcSnapshotHash: string;
  totalAvcCount: number;
  generatedCount: number;
  replacedCount: number;
  unresolvedCount: number;
  neverallowConflictCount: number;
  validationTool?: string;
  validationPassed: boolean;
  validationOutput?: string;
  rolledBack: boolean;
  snapshotPath?: string;
  canSwitchEnforcing: boolean;
  gateBasis: string[];
}

export interface EnforcingSwitchDiffFile {
  relFile: string;
  line: number;
  oldLine: string;
  newLine: string;
  unifiedDiff: string;
}

export interface EnforcingSwitchDiffPlan {
  workTreeRoot: string;
  currentMode: string;
  files: EnforcingSwitchDiffFile[];
  combinedDiff: string;
}

export interface SharedBlocksRepairResult {
  sourceImage: string;
  outputImage: string;
  beforeHasSharedBlocks: boolean;
  afterHasSharedBlocks: boolean;
  beforeRoCompatHex: string;
  afterRoCompatHex: string;
  beforeFileCount: number;
  afterFileCount: number;
  beforeDigest: string;
  afterDigest: string;
  verified: boolean;
  method: string;
}

export interface ErofsAlgoOption {
  algo: string;
  source: string;
  detail?: string;
}

export interface ErofsAlgoReport {
  options: ErofsAlgoOption[];
  recommended: string;
}

export interface FstabConsistencyIssue {
  line: number;
  mountPoint: string;
  fstabType: string;
  actualType: string;
}

export interface FstabConsistencyReport {
  path: string;
  checked: number;
  consistent: boolean;
  issues: FstabConsistencyIssue[];
}

export interface VendorBootBudgetReport {
  workDir: string;
  headerVersion: number;
  partitionLimitBytes: number;
  limitSource: string;
  originalImageBytes: number;
  ramdiskTotalBytes: number;
  estimatedBytes: number;
  remainingBytes: number;
  overflowBytes: number;
  overBudget: boolean;
  fragments?: Array<{
    index: number;
    name: string;
    typeName: string;
    size: number;
    format: string;
  }>;
}

export interface RedactionCounts {
  total: number;
  credentials: number;
  serials: number;
  imeis: number;
  ips: number;
  wifiSsids: number;
  emails: number;
}

export interface VintfAlignedItem {
  key: string;
  interface: string;
  instance: string;
  format?: string;
  donorFile?: string;
  baseFile?: string;
  donorVersion?: string;
  baseVersion?: string;
  status: 'base_only' | 'donor_only' | 'version_diff' | 'matrix_required_missing' | 'matched';
  matrixRequiredMissing: boolean;
  matrixSourceFile?: string;
  matrixRequiredVersion?: string;
  donorRawBlock?: string;
  baseRawBlock?: string;
}

export interface VintfAlignReport {
  donorRoot: string;
  baseRoot: string;
  donorManifestFiles: string[];
  baseManifestFiles: string[];
  matrixFiles: string[];
  items: VintfAlignedItem[];
  baseOnlyCount: number;
  donorOnlyCount: number;
  versionDiffCount: number;
  matrixMissingCount: number;
  matchedCount: number;
}

export interface VintfAlignSelection {
  key: string;
  choice: 'donor' | 'base' | 'ignore';
}

export interface VintfPatchFileDiff {
  relPath: string;
  absPath: string;
  changedHals: number;
  unifiedDiff: string;
}

export interface VintfAlignPatchPlan {
  baseRoot: string;
  files: VintfPatchFileDiff[];
  combinedDiff: string;
  applied: boolean;
  snapshotId?: string;
}

export interface KnowledgeCheckItem {
  kind: 'prop' | 'path' | 'log' | 'cmd';
  value: string;
}

export interface KnowledgeEntry {
  id: string;
  symptom: string;
  area: string;
  checks: KnowledgeCheckItem[];
  fixes: string[];
  confidence: 'verified' | 'unverified' | '存疑' | string;
  source: string;
  keywords?: string[];
  markdown?: string;
}

export interface KnowledgeSearchResult {
  query: string;
  totalCount: number;
  items: KnowledgeEntry[];
}

export interface SchemeRunCommandItem {
  stepIndex: number;
  cmd: string;
  args: string[];
  expandedExample: string;
  varsUsed: string[];
  workDir?: string;
  hash: string;
  source: string;
}

export interface SchemeRunCommandsInspection {
  schemeId?: string;
  schemeHash: string;
  source: string;
  sourceHash?: string;
  commands: SchemeRunCommandItem[];
}

export interface StructuredReleaseNotes {
  donorVersion: string;
  targetVersion: string;
  baseVersion: string;
  flashCommands: string[];
  wipeData: string;
  selinuxStatus: 'enforcing' | 'permissive' | 'unknown';
  knownIssues: string[];
  wontFix: string[];
  rollbackSteps: string[];
  changelog: string[];
  artifactSha256: Record<string, string>;
}

export interface ReleaseNotesAuditItem {
  field: string;
  label: string;
  status: 'ok' | 'missing';
  jumpCardType?: string;
}

export interface ReleaseNotesAudit {
  complete: boolean;
  missingCount: number;
  items: ReleaseNotesAuditItem[];
}

export interface ReleaseNotesExportBundle {
  notes: StructuredReleaseNotes;
  audit: ReleaseNotesAudit;
  markdown: string;
  json: string;
}

export interface FlashTemplateOptions {
  ab: boolean;
  dynamicPartitions: boolean;
  vendor: 'generic' | 'mtk' | 'qualcomm';
  includeWipe: boolean;
}

export interface FlashTemplateBundle {
  options: FlashTemplateOptions;
  fastbootBat: string;
  fastbootSh: string;
  twrpUpdateBinary: string;
  twrpUpdaterScript: string;
}

export interface UpdateCheckResult {
  currentVersion: string;
  latestVersion: string;
  latestTag: string;
  updateAvailable: boolean;
  isDevBuild: boolean;
  skipped?: boolean;
  checkSource?: string;
  releaseName: string;
  releaseNotes: string;
  publishedAt: string;
  releaseUrl: string;
  assetName?: string;
  assetDownloadUrl?: string;
  assetSizeBytes?: number;
  checksumsUrl?: string;
  checkedAt: string;
}

export interface DownloadUpdateRequest {
  version: string;
  tag: string;
  assetName: string;
  assetDownloadUrl: string;
  checksumsUrl: string;
  expectedSize?: number;
}

export interface StagedUpdate {
  version: string;
  tag: string;
  stagingDir: string;
  zipPath: string;
  extractDir: string;
  expectedSha256: string;
  actualSha256: string;
  checksumSource: string;
  fileCount: number;
  pluginFiles: string[];
  downloadedAt: string;
}

export interface MigrationExportResult {
  zipPath: string;
  settingsIncluded: boolean;
  schemeCount: number;
  recipeCount: number;
  exportedAt: string;
}

export interface MigrationImportResult {
  zipPath: string;
  backupDir?: string;
  settingsImported: boolean;
  schemeCount: number;
  recipeCount: number;
  relocatedFields?: string[];
  missingPaths?: string[];
  importedAt: string;
}

export interface DataCleanupBucket {
  id: string;
  label: string;
  path: string;
  sizeBytes: number;
  fileCount: number;
  cleanableBytes: number;
  cleanableFiles: number;
  retentionRule: string;
}

export interface DataCleanupSummary {
  dataRoot: string;
  totalBytes: number;
  cleanableBytes: number;
  retentionDays: number;
  keepLatest: number;
  protectedNote: string;
  buckets: DataCleanupBucket[];
  scannedAt: string;
}

export interface DataCleanupResult {
  freedBytes: number;
  removedCount: number;
  summary: DataCleanupSummary;
}

export interface SourcedValue<T> {
  value: T;
  source: ValueSource;
  sourceLabel: string;
}

export interface EffectiveConfig {
  compressionLevel: SourcedValue<number>;
  outputFormat: SourcedValue<string>;
  verifyAfterRepack: SourcedValue<boolean>;
}

export interface LayerOverrides {
  layerName?: string;
  compressionLevel?: number;
  outputFormat?: string;
  verifyAfterRepack?: boolean;
}

export interface SystemThemeInfo {
  accentAvailable: boolean;
  accentHex: string;
  accentSource: string;
  themeAvailable: boolean;
  systemIsDark: boolean;
}

export interface DiskSpaceInfo {
  targetPath: string;
  resolvedAnchor: string;
  freeBytes: number;
  totalBytes: number;
}

export interface DiagnosticBundlePreview {
  files: string[];
  entryCount: number;
  taskCount: number;
  redactionNote: string;
  redactionHits?: RedactionCounts;
}

export type TaskStatus = 'queued' | 'running' | 'succeeded' | 'failed' | 'cancelled';

export interface ComparisonEntry {
  kind: string;
  bytes: number;
  sha256?: string;
  target?: string;
  format?: string;
  logicalBytes?: number;
  filesystem?: string;
  avb?: string;
}

export interface PropKeyChange {
  key: string;
  status: 'added' | 'removed' | 'modified';
  before?: string;
  after?: string;
}

export interface DiffLine {
  op: 'hunk' | 'ctx' | 'add' | 'del';
  oldLine?: number;
  newLine?: number;
  text: string;
}

export interface FileContentDiff {
  path: string;
  category: string;
  kind: 'prop' | 'text' | 'binary' | 'symlink';
  summary: string;
  beforeBytes: number;
  afterBytes: number;
  addedLines: number;
  removedLines: number;
  truncated?: boolean;
  note?: string;
  propChanges?: PropKeyChange[];
  lines?: DiffLine[];
}

export interface PropFileDiffSummary {
  path: string;
  status: 'added' | 'removed' | 'modified';
  changes: PropKeyChange[];
}

export interface FirmwareComparisonChange {
  path: string;
  status: 'added' | 'removed' | 'modified';
  category?: string;
  deltaBytes?: number;
  diffHint?: string;
  propChanges?: PropKeyChange[];
  before?: ComparisonEntry;
  after?: ComparisonEntry;
}

export interface FirmwareComparison {
  reportDir: string;
  leftSha256?: string;
  rightSha256?: string;
  added: number;
  removed: number;
  modified: number;
  same: number;
  partitions: number;
  changedPartitions: number;
  categoryCounts?: Record<string, number>;
  propSummaries?: PropFileDiffSummary[];
  changes: FirmwareComparisonChange[];
}

export interface TaskSnapshot {
  id: string;
  kind: string;
  title: string;
  status: TaskStatus;
  percent: number;
  stageText: string;
  createdAt: string;
  startedAt?: string;
  finishedAt?: string;
  elapsedMs: number;
  processedBytes?: number;
  totalBytes?: number;
  bytesPerSec?: number;
  etaSeconds?: number;
  peakRssBytes?: number;
  resultData?: unknown;
  error?: PublicError;
}

export type LogLevel = 'DEBUG' | 'INFO' | 'WARN' | 'ERROR';

export interface LogEntry {
  id: number;
  timestamp: string;
  level: LogLevel;
  tag: string;
  errorCode?: string;
  message: string;
  translation?: string;
  detail?: string;
  source: 'app' | 'device' | 'audit' | 'user';
  caller?: string;
  goroutineId?: number;
  taskId?: string;
  durationMs?: number;
}

export interface LogFilter {
  minLevel: string;
  tag: string;
  keyword: string;
  useRegex: boolean;
  afterId: number;
  limit: number;
  onlyIds?: number[];
  taskId?: string;
  minDurationMs?: number;
  translatedOnly?: boolean;
  includeTranslation?: boolean;
}

export interface BootstrapState {
  builtinScheme: LayerOverrides;
  activeSchemeId?: string;
  appVersion: string;
  installDir?: string;
  dataRoot: string;
  configPath: string;
  activeLogDir: string;
  settings: GlobalSettings;
  effective: EffectiveConfig;
  systemTheme: SystemThemeInfo;
  projectsDisk?: DiskSpaceInfo;
  goVersion: string;
  tasks: TaskSnapshot[];
  startupNotices?: string[];
}

export interface SelfCheckReport {
  checkedAt: string;
  unicodePathPassed: boolean;
  unicodeProbeSha256: string;
  projectsFreeBytes: number;
  projectsTotalBytes: number;
  accentDetected: boolean;
  accentSource: string;
  activeLogDir: string;
}

export interface SuperLayout {
  sourcePath: string;
  fileBytes: number;
  logicalBytes: number;
  sparse: boolean;
  slot: number;
  geometry: { metadataMaxBytes: number; slotCount: number; logicalBlockSize: number; backup: boolean };
  metadataBackup: boolean;
  groups: { name: string; maximumBytes: number }[];
  devices: { name: string; sizeBytes: number; alignment: number; alignmentOffset: number }[];
  partitions: { name: string; group: string; sizeBytes: number; unavailable?: string }[];
}

export interface SuperExport {
  outputDir: string;
  imagePath?: string;
  partition: { name: string; sizeBytes: number };
  sha256: string;
}

export interface SuperBatchExport {
  outputDir: string;
  previewId: string;
  items: {
    imagePath: string;
    partition: { name: string; sizeBytes: number };
    sha256: string;
  }[];
}

export interface SuperReplacementItem {
  partition: string;
  path: string;
}

export interface QuickImageSummary {
  path: string;
  fileName?: string;
  fileBytes: number;
  isSparse: boolean;
  sparseBlockSize?: number;
  logicalBytes: number;
  filesystem: string;
  blockSize: number;
  totalBlocks: number;
  uuid?: string;
  volumeLabel?: string;
  isCompressed?: boolean;
  hasSharedBlocks?: boolean;
  warnings?: string[];
}

export interface BatchUnpackItem {
  sourcePath: string;
  partitionName?: string;
  filesystem?: string;
  projectDir?: string;
  workTreeDir?: string;
  contextDir?: string;
  fileCount?: number;
  status: 'succeeded' | 'failed';
  errorMessage?: string;
}

export interface BatchUnpackResult {
  total: number;
  succeeded: number;
  failed: number;
  items: BatchUnpackItem[];
}

export interface Ext4RepackOptions {
  workTree: string;
  outputSparseMode: 'keep' | 'raw' | 'sparse';
  sizeMode: 'keep' | 'auto' | 'custom';
  autoMarginMiB: number;
  customSizeMiB: number;
  outputFileName: string;
}

export interface ErofsRepackOptions {
  workTree: string;
  outputSparseMode: 'keep' | 'raw' | 'sparse';
  compressor: string;
  pclusterBytes: number;
  outputFileName: string;
}

export interface UnpackedBootMeta {
  schemaVersion: number;
  engine?: string;
  sourcePath: string;
  sourceSha256: string;
  originalFileSize: number;
  headerVersion: number;
  pageSize: number;
  rawOsVersion: number;
  osVersion: string;
  securityPatchLevel: string;
  boardName?: string;
  cmdline?: string;
  ramdiskFormat: string;
  ramdiskExtracted: boolean;
  ramdiskEntryCount: number;
  hasKernel: boolean;
  hasRamdisk: boolean;
  hasSecond: boolean;
  hasRecoveryDtbo: boolean;
  hasDtb: boolean;
  hasBootSignature: boolean;
  hasAvbFooter: boolean;
  kernelBanner: string;
  components: string[];
}

export interface BootWorkDirSummary {
  workDir: string;
  projectName: string;
  ramdiskDir?: string;
  modTime: string;
  meta: UnpackedBootMeta;
}

export interface BootRepackDirRequest {
  workDir: string;
  outputPath?: string;
  engine?: string;
  cmdlineOverride: string;
  clearCmdline: boolean;
  ramdiskFormat: string;
  padToOriginal: boolean;
}

export interface BootRepackExport {
  imagePath: string;
  imageBytes: number;
  imageSha256: string;
  headerVersion: number;
  ramdiskFormat: string;
  ramdiskEntries: number;
  cmdline: string;
  padded: boolean;
  outputDir: string;
  reportPath: string;
  readbackInfo: BootImageInfo;
}

export interface FsConfigEntry {
  relPath: string;
  uid: number;
  gid: number;
  mode: number;
  capabilities: number;
}

export interface Ext4RepackResult {
  imagePath: string;
  outputDir: string;
  reportDir: string;
  partition: string;
  sparse: boolean;
  imageBytes: number;
  filesVerified: number;
  nodesVerified: number;
  symlinksVerified: number;
  hardLinksVerified: number;
  labelledNodes: number;
  unlabelledNodes: number;
  capabilityNodes: number;
}

export interface ErofsRepackResult {
  partition: string;
  outputDir: string;
  reportDir: string;
  sparse: boolean;
  outcome: { imagePath: string; imageBytes: number; compressor: string };
  filesChecked: number;
  fsConfigMatched: number;
  selinuxMatched: number;
  unlabelledNodes?: number;
  symlinksMatched: number;
}

export interface FastbootImage {
  member: string;
  name: string;
  bytes: number;
  logicalBytes: number;
  sparse: boolean;
  formatIssue?: boolean;
  filesystem?: string;
}

export interface ROMInfo {
  rawInput: string;
  recognized: boolean;
  modelCode?: string;
  modelName?: string;
  systemFamily?: string;
  version?: string;
  versionCode?: string;
  androidLetter?: string;
  androidVersion?: string;
  deviceProjectCode?: string;
  regionCode?: string;
  regionLabel?: string;
  carrierCode?: string;
  carrierLabel?: string;
  buildDate?: string;
  notes?: string[];
}

export interface WorkspaceStorageItem {
  path: string;
  name: string;
  kind: string;
  kindLabel: string;
  sizeBytes: number;
  fileCount: number;
  modTime: string;
  projectId?: string;
}

export interface WorkspaceStorageSummary {
  totalBytes: number;
  itemCount: number;
  disk?: DiskSpaceInfo;
  items: WorkspaceStorageItem[];
}

export interface FastbootPreview {
  source: string;
  sha256: string;
  images: FastbootImage[];
  avb: AVBOverview;
  romInfo?: ROMInfo;
}

export interface FactoryChecksumAuditResult {
  sourceSha256: string;
  manifests: number;
  matched: number;
  mismatched: number;
  unchecked: number;
  entries: {
    manifest: string;
    entry?: string;
    target?: string;
    algorithm?: string;
    status: 'match' | 'mismatch' | 'unchecked';
    expected?: string;
    actual?: string;
    reason?: string;
  }[];
  previewId: string;
  reportDir: string;
}

export interface VBMetaDescriptor {
  kind: 'hash' | 'hashtree' | 'chain';
  partition: string;
  usesAB: boolean;
  publicKeySha256?: string;
  rollbackLocation?: number;
}

export interface VBMetaEntry {
  member: string;
  kind?: 'vbmeta' | 'footer' | 'none';
  footer?: { originalBytes: number; vbmetaOffset: number; vbmetaBytes: number };
  issue?: string;
  metadata?: {
    algorithm: string;
    signatureStatus: 'valid' | 'unsigned' | 'invalid' | 'unsupported';
    rollbackIndex: string;
    rollbackLocation: number;
    publicKeySha256?: string;
    knownTestKey?: boolean;
    flags: number;
    descriptors: VBMetaDescriptor[];
  };
}

export interface AVBReference {
  member: string;
  vbmetaMember: string;
  kind: VBMetaDescriptor['kind'];
  rollbackLocation?: number;
  keyMatches?: boolean;
}

export interface AVBOverview {
  vbmeta: VBMetaEntry[];
  references: AVBReference[];
}

export interface AVBTrustAnchor {
  path: string;
  sha256: string;
  bits: number;
}

export interface AVBSigningKey {
  path: string;
  sha256: string;
  bits?: number;
  knownTestKey: boolean;
}

export interface AVBSignResult {
  imageBytes: number;
  imagePath: string;
  imageSha256: string;
  outputDir: string;
  reportDir: string;
  key: Omit<AVBSigningKey, 'path'>;
  after: NonNullable<VBMetaEntry['metadata']>;
  footer?: {
    sparse: boolean;
    logicalBytes: number;
    logicalSha256: string;
    templateSparse: boolean;
    payloadSparse: boolean;
    partition: string;
    payloadSha256: string;
    hashtree?: { algorithm: string; treeBytes: string; dataBlockSize: number };
    content: { status: string; actual?: string };
    after: { originalBytes: number; vbmetaOffset: number; vbmetaBytes: number };
  };
  hashUpdate?: {
    kind: 'hash' | 'hashtree' | 'chain';
    originalTreeBytes: string;
    replacementTreeBytes: string;
    partition: string;
    algorithm: string;
    originalBytes: string;
    replacementBytes: string;
    originalDigest: string;
    replacementDigest: string;
    footerVerified: boolean;
  };
  flagsUpdate?: {
    before: number;
    after: number;
    hashtreeDisabled: boolean;
    verificationDisabled: boolean;
    fstabUntouched: boolean;
  };
}

export interface AVBTrustAudit {
  anchorSha256: string;
  entries: {
    member: string;
    parent?: string;
    partition?: string;
    status: 'verified' | 'mismatch' | 'unchecked';
    reason?: string;
  }[];
}

export interface AVBImageInspection {
  path: string;
  kind: 'none' | 'footer' | 'vbmeta';
  logicalBytes: number;
  sparse: boolean;
  footer?: { originalBytes: number; vbmetaOffset: number; vbmetaBytes: number };
  metadata?: VBMetaEntry['metadata'];
  checks?: {
    partition: string;
    kind: 'hash' | 'hashtree';
    status: 'match' | 'mismatch' | 'unchecked';
    reason?: string;
  }[];
}

export interface HashAuditReport {
  archiveSha256: string;
  entries: {
    member: string;
    vbmetaMember: string;
    vbmetaStatus: string;
    kind: 'hash' | 'hashtree';
    status: 'match' | 'mismatch' | 'unchecked';
    reason?: string;
  }[];
}

export interface ArchiveHashExport extends HashAuditReport {
  previewId: string;
  reportDir: string;
  trust?: AVBTrustAudit;
}

export interface FastbootExport {
  previewId: string;
  image: FastbootImage;
  imagePath: string;
  outputDir: string;
  filesystem?: string;
}

export interface FastbootReplacement {
  member: string;
  source: string;
}

export interface FastbootProjectSummary {
  id: string;
  directory: string;
  source: string;
  createdAt: string;
  imageCount: number;
}

export interface FastbootProject extends FastbootProjectSummary {
  sourceSha256: string;
  sourceAvailable: boolean;
  images: { image: FastbootImage; path: string; sha256: string; filesystem?: string; available: boolean }[];
}

export interface FastbootProjectBaseline {
  projectId: string;
  sourceBytes: number;
  checkedAt: string;
  images: FastbootImage[];
  metadata: AVBOverview;
  content: HashAuditReport;
  trust?: AVBTrustAudit;
  super?: FastbootSuperBaseline[] | null;
  partitions?: FastbootPartitionBaseline[] | null;
  noReference: string[];
  unchecked: string[];
  reportDir: string;
}

export interface FastbootPartitionBaseline {
  member: string;
  slot?: number;
  partition?: string;
  filesystem?: 'ext4' | 'erofs';
  issue?: string;
}

export interface FastbootSuperBaseline {
  member: string;
  shards?: string[];
  status: 'complete' | 'partial' | 'unchecked';
  issue?: string;
  slots: {
    slot: number;
    status: FastbootSuperBaseline['status'];
    issue?: string;
    layout?: SuperLayout;
  }[];
}

export interface FastbootHashRepairResult extends AVBSignResult {
  previewId: string;
  vbmeta: string;
}

export interface FastbootRepackResult {
  outputFormat?: 'fastboot_tgz' | 'fastboot_script';
  previewId: string;
  archivePath?: string;
  packageDir?: string;
  outputDir: string;
  reportDir: string;
  sizeBytes: number;
  sha256: string;
  verifiedMembers: number;
  unchangedMembers: number;
  preservedScripts: number;
  scripts?: string[];
  changes: { member: string; originalBytes: number; newBytes: number; sha256: string }[];
  checksumUpdates?: {
    manifest: string;
    target: string;
    entry?: string;
    algorithm: 'md5' | 'crc32' | 'sparsecrc32';
    before: string;
    after: string;
    downloadLimit?: number;
  }[];
  checksumIssues?: {
    manifest: string;
    target?: string;
    entry?: string;
    code: string;
    message: string;
    expected?: string;
    actual?: string;
  }[];
  unchecked: string[];
  avb: {
    after: AVBOverview;
    affected: AVBReference[];
    beforeTrust?: AVBTrustAudit;
    afterTrust?: AVBTrustAudit;
    baseline?: {
      repairIssue?: string;
      kind: 'trust' | 'hash' | 'hashtree';
      member: string;
      vbmeta?: string;
      before: string;
      after: string;
      result: 'regression' | 'retained' | 'preexisting' | 'resolved' | 'unconfirmed';
    }[];
    hashes: HashAuditReport;
    rollback: {
      member: string;
      before?: string;
      after: string;
      location?: number;
      result: 'no_baseline' | 'location_unknown' | 'location_changed' | 'not_decreased';
    }[];
  };
}

export interface SuperRepackResult {
  imagePath: string;
  outputDir: string;
  previewId: string;
  replacement?: string;
  replacements?: string[];
  sparse: boolean;
  sizeBytes: number;
  partitionHashes: Record<string, string>;
}

export interface PropRow {
  line: number;
  key: string;
  value: string;
}

export interface PropEdit extends PropRow {
  delete: boolean;
}

export interface PropRevision {
  id: number;
  time: string;
  action: 'edit' | 'restore';
  restoreId?: number;
  changes: { key: string; before: string | null; after: string | null }[];
  edit?: PropEdit;
}

export interface CompositeSegment {
  offsetBytes: number;
  format: 'ext4' | 'super';
  label: string;
  expectedBytes: number;
  availableBytes: number;
  superDevices?: number;
  superPartitions?: number;
  superReadable: number;
}

export interface CompositeScan {
  sourcePath: string;
  sourceBytes: number;
  segments: CompositeSegment[];
}

interface CompositeImage {
  imagePath: string;
  segment: CompositeSegment;
}

interface CompositeExportDetails {
  scanId: string;
  outputDir: string;
  reportDir: string;
}

export interface CompositeExport extends CompositeImage, CompositeExportDetails {}

export interface CompositeBatchExport extends CompositeExportDetails {
  images: CompositeImage[];
}

export interface CompositeReplaceExport extends CompositeExport {
  imageBytes: number;
  outsideSegmentBytes: number;
  filesystemWarning?: string;
}

export interface Ext4LayoutResult {
  partition: string;
  imagePath: string;
  relativePath: string;
  imageBytes: number;
  filesystemBytes: number;
  changedBytes: number;
  oldFileBytes: number;
  newFileBytes: number;
  filesystemWarning?: string;
  outputDir: string;
  reportDir: string;
}

export interface PropSnapshot {
  workTree: string;
  path: string;
  sha256: string;
  properties: PropRow[];
  history: PropRevision[];
}

export interface SchemeStepSpec {
  name: string;
  params: string;
  description: string;
}

export interface SchemeVariableSpec {
  name: string;
  placeholder: string;
  description: string;
}

export interface SchemeCatalogMeta {
  schemaVersion: number;
  steps: SchemeStepSpec[];
  variables: SchemeVariableSpec[];
}

export interface SchemeCondition {
  var?: string;
  equals?: string;
  notEquals?: string;
  contains?: string;
  matches?: string;
  all?: SchemeCondition[];
  any?: SchemeCondition[];
}

export interface SchemePipelineStep {
  step: string;
  params?: Record<string, unknown>;
  filter?: string[];
  when?: SchemeCondition;
  steps?: SchemePipelineStep[];
}

export interface SchemeDocument {
  schemaVersion: number;
  meta: {
    name: string;
    author: string;
    description?: string;
    version?: string;
    derivedFromBuiltin?: string;
    derivedBuiltinVersion?: string;
  };
  appliesTo: {
    packageFeatures: string[];
    models: string[];
    versionRange: string;
  };
  overrides?: LayerOverrides;
  propLinks?: string[][];
  pipeline: SchemePipelineStep[];
}

export interface SchemeEntry {
  id: string;
  builtin: boolean;
  readOnly: boolean;
  active: boolean;
  source?: string;
  sourceHash?: string;
  path: string;
  builtinUpdateAvailable?: boolean;
  latestBuiltinVersion?: string;
  document: SchemeDocument;
  rawYaml: string;
}

export interface SchemeDryRunInput {
  packagePath: string;
  model: string;
  version: string;
  partitions: string[];
  outputDir: string;
}

export interface SchemeDryRunStepTrace {
  index: number;
  step: string;
  partition?: string;
  status: 'would_run' | 'skipped_condition' | 'skipped_filter';
  resolvedParams?: Record<string, string>;
  summary: string;
}

export interface SchemeDryRunReport {
  schemeName: string;
  valid: boolean;
  warnings?: string[];
  traces: SchemeDryRunStepTrace[];
}

export interface SchemeMatchInput {
  packageFeatures: string[];
  model: string;
  version: string;
}

export interface SchemeMatchResult {
  candidates: {
    id: string;
    name: string;
    builtin: boolean;
    specificity: number;
    reason: string;
    scopeSummary: string;
  }[];
  selected?: {
    id: string;
    name: string;
    builtin: boolean;
    specificity: number;
    reason: string;
    scopeSummary: string;
  };
  conflict: boolean;
}

export interface DebloatAppItem {
  relPath: string;
  dirName: string;
  category: string;
  apkPath: string;
  apkCount: number;
  packageName?: string;
  versionName?: string;
  versionCode?: string;
  sizeBytes: number;
  fileCount: number;
  riskLevel: 'high' | 'low' | 'unknown';
  riskReason: string;
  systemMountPath: string;
  displayName?: string;
  ecosystem?: string;
  removalSafety?: string;
  descriptionZh?: string;
  impactWarningZh?: string;
  dependencies?: string[];
}

export interface DebloatScanResult {
  workTree: string;
  partition: string;
  scannedAt: string;
  totalApps: number;
  totalBytes: number;
  apps: DebloatAppItem[];
}

export interface DebloatChecklistExport {
  schemaVersion: number;
  generatedAt: string;
  workTree: string;
  partition?: string;
  mode: 'remove' | 'module';
  totalApps: number;
  totalBytes: number;
  list: string[];
  apps: DebloatAppItem[];
  reportDir: string;
  yamlPath: string;
  jsonPath: string;
}

export interface DebloatModuleExport {
  zipPath: string;
  zipSha256: string;
  zipBytes: number;
  moduleId: string;
  verifiedFiles: number;
  replacePaths: string[];
  apps: DebloatAppItem[];
  totalBytes: number;
  outputDir: string;
  reportDir: string;
  reportPath: string;
}

export interface DebloatRemoveExport {
  workTree: string;
  removedCount: number;
  freedBytes: number;
  removedApps: DebloatAppItem[];
  remainingApps: number;
  highRiskCount: number;
  workTreeEdited: boolean;
  reportDir: string;
  reportPath: string;
}

export interface DebloatPreset {
  id: string;
  name: string;
  description?: string;
  mode?: 'module' | 'remove' | '';
  packages?: string[];
  relPaths?: string[];
  replacePaths?: string[];
  updatedAt: string;
}

export interface RecipePropEditRule {
  file: string;
  key: string;
  value?: string;
  delete?: boolean;
}

export interface RecipeDebloatPlan {
  mode: 'module' | 'remove';
  paths: string[];
}

export interface RecipeDocument {
  schemaVersion: number;
  meta: {
    name: string;
    description?: string;
    createdAt?: string;
    sourceModel?: string;
    sourceVersion?: string;
  };
  targetLayout: {
    partition: string;
    filesystem?: string;
    requiredFiles?: string[];
    requiredAppDirs?: string[];
  };
  propEdits?: RecipePropEditRule[];
  debloat?: RecipeDebloatPlan;
}

export interface RecipeEntry {
  id: string;
  path: string;
  document: RecipeDocument;
  rawYaml: string;
}

export interface RecipeCaptureRequest {
  workTree: string;
  name: string;
  description?: string;
  sourceModel?: string;
  sourceVersion?: string;
  propEdits?: RecipePropEditRule[];
  debloatMode?: 'module' | 'remove';
  debloatPaths?: string[];
}

export interface RecipeCaptureResult extends RecipeEntry {
  projectMirrorPath?: string;
}

export interface RecipeCompatibilityIssue {
  kind: 'partition_mismatch' | 'filesystem_mismatch' | 'missing_file' | 'missing_app_dir';
  target: string;
  expected?: string;
  actual?: string;
  message: string;
}

export interface RecipeCompatibilityReport {
  recipeName: string;
  compatible: boolean;
  targetWorkTree: string;
  targetPartition: string;
  targetFilesystem: string;
  checkedFiles: number;
  checkedAppDirs: number;
  issues: RecipeCompatibilityIssue[];
}

export interface RecipePropReplayItem {
  file: string;
  key: string;
  action: 'set' | 'append' | 'delete' | 'unchanged';
  appliedCount: number;
}

export interface RecipeReplayExport {
  recipeId: string;
  recipeName: string;
  compatibility: RecipeCompatibilityReport;
  propEditsApplied: number;
  propFilesTouched: string[];
  propItems?: RecipePropReplayItem[];
  debloatModule?: {
    zipPath: string;
    zipSha256: string;
    zipBytes: number;
    moduleId: string;
    verifiedFiles: number;
    replacePaths: string[];
  };
  debloatRemove?: {
    workTree: string;
    removedCount: number;
    freedBytes: number;
    remainingApps: number;
    highRiskCount: number;
  };
  replayedAt: string;
  moduleOutputDir?: string;
  reportDir: string;
  reportPath: string;
}

export interface PartitionWorkTreeSummary {
  workTree: string;
  projectDir: string;
  projectName: string;
  contextDir?: string;
  partition: string;
  filesystem: string;
  wasSparse?: boolean;
  logicalBytes?: number;
  originalFileBytes?: number;
  blockSize?: number;
  compressor?: string;
  pclusterBytes?: number;
  mountPoint?: string;
  fileCount?: number;
  sourceSha256?: string;
  modTime: string;
}

export interface BatchReplayItemResult {
  workTree: string;
  partition?: string;
  filesystem?: string;
  status: 'succeeded' | 'blocked' | 'failed' | 'skipped';
  compatibility?: RecipeCompatibilityReport;
  result?: RecipeReplayExport;
  errorCode?: string;
  errorMessage?: string;
  moduleOutputDir?: string;
}

export interface BatchReplayExport {
  recipeId: string;
  recipeName: string;
  startedAt: string;
  completedAt: string;
  totalTargets: number;
  succeededCount: number;
  blockedCount: number;
  failedCount: number;
  cancelled: boolean;
  skippedCount: number;
  items: BatchReplayItemResult[];
  reportDir: string;
  reportPath: string;
  markdownPath: string;
}

export interface PluginManifest {
  type: string;
  protocol_version: number;
  name: string;
  version: string;
  description?: string;
  format_features?: string[];
  supported_tasks?: string[];
}

export interface PluginInfo {
  id: string;
  fileName: string;
  binaryPath: string;
  sourceDir: string;
  status: 'ready' | 'protocol_mismatch' | 'error';
  manifest?: PluginManifest;
  errorCode?: string;
  errorMessage?: string;
  probedAt: string;
}

export interface PluginWorkspaceInfo {
  protocolVersion: number;
  pluginDirs: string[];
  plugins: PluginInfo[];
}

export interface PluginRunRequest {
  pluginId: string;
  taskType: string;
  inputPath: string;
  outputRoot?: string;
  paramsJson?: string;
  timeoutSec?: number;
}

export interface PluginRunExport {
  pluginId: string;
  pluginName: string;
  taskId: string;
  taskType: string;
  inputPath: string;
  outputDir: string;
  manifest: PluginManifest;
  result: {
    type: string;
    artifacts: string[];
    summary?: string;
    metadata?: Record<string, unknown>;
  };
  elapsedMs: number;
  reportDir: string;
  reportPath: string;
}

export interface SchemeRunRequest {
  schemeId?: string;
  rawYaml?: string;
  packagePath: string;
  model?: string;
  version?: string;
  partitions?: string[];
  outputRoot?: string;
  confirmRunCommand?: boolean;
  approvedCommandHashes?: string[];
}

export interface SchemeStepExecution {
  index: number;
  step: string;
  partition?: string;
  status: 'succeeded' | 'skipped_condition' | 'skipped_filter' | 'failed';
  resolvedParams?: Record<string, string>;
  summary: string;
  artifacts?: string[];
  elapsedMs: number;
  errorCode?: string;
  errorMessage?: string;
}

export interface SchemeRunExport {
  schemeId?: string;
  schemeName: string;
  packagePath: string;
  outputDir: string;
  model?: string;
  version?: string;
  startedAt: string;
  completedAt: string;
  passed: boolean;
  totalSteps: number;
  succeededCount: number;
  skippedCount: number;
  failedCount: number;
  artifacts: string[];
  steps: SchemeStepExecution[];
  reportDir: string;
  reportPath: string;
  markdownPath: string;
}

export interface BootImageInfo {
  path: string;
  fileSize: number;
  sha256: string;
  sha1: string;
  headerVersion: number;
  headerSize: number;
  pageSize: number;
  kernelSize: number;
  ramdiskSize: number;
  secondSize?: number;
  recoveryDtboSize?: number;
  dtbSize?: number;
  signatureSize?: number;
  osVersion: string;
  securityPatchLevel: string;
  boardName?: string;
  cmdline?: string;
  kernelBanner: string;
  ramdiskFormat: string;
  ramdiskEntryCount: number;
  hasAvbFooter: boolean;
  isInitBootStyle: boolean;
  recommendedHint: string;
}

export interface RootInjectAppRequest {
  provider: 'magisk' | 'kernelsu' | 'apatch';
  inputImagePath: string;
  payloadPath: string;
  auxLkmPath?: string;
  kpToolsPath?: string;
  superKey?: string;
  outputRoot?: string;
  outputName?: string;
  keepVerity: boolean;
  keepForceEncrypt: boolean;
  patchVbmetaFlag: boolean;
  recoveryMode: boolean;
  preserveSize: boolean;
}

export interface RootInjectResult {
  provider: string;
  modeDescription: string;
  inputImagePath: string;
  inputSha256: string;
  outputImagePath: string;
  outputSize: number;
  outputSha256: string;
  headerVersion: number;
  oldKernelBanner: string;
  newKernelBanner: string;
  ramdiskFormat: string;
  ramdiskEntryBefore: number;
  ramdiskEntryAfter: number;
  injectedArtifacts: string[];
  hadAvbFooter: boolean;
  avbWarning?: string;
  warnings?: string[];
  verified: boolean;
  reportJsonPath?: string;
  reportMdPath?: string;
  completedAt: string;
}

export interface RootInjectExport {
  result: RootInjectResult;
  outputDir: string;
  reportDir: string;
}

export interface BootAnimDesc {
  width: number;
  height: number;
  fps: number;
  partCount: number;
  frameCount: number;
  storeOnly: boolean;
  rawDesc?: string;
  thumbnails?: string[];
}

export interface BootAnimEntry {
  relativePath: string;
  sizeBytes: number;
  sha256: string;
  desc: BootAnimDesc;
}

export interface ImageResource {
  relativePath: string;
  sizeBytes: number;
  width: number;
  height: number;
  format: string;
  thumbnailUrl: string;
}

export interface FontResource {
  relativePath: string;
  sizeBytes: number;
  format: string;
  sha256: string;
}

export interface OdexEntry {
  relativePath: string;
  kind: string;
  sizeBytes: number;
  pairedPackage?: string;
  hasEmbeddedDex: boolean;
  safeToStrip: boolean;
  reason: string;
}

export interface WorkTreeResourceScan {
  workTree: string;
  bootAnimations: BootAnimEntry[];
  images: ImageResource[];
  fonts: FontResource[];
  odexArtifacts: OdexEntry[];
  totalImages: number;
  truncatedImages: boolean;
}

export interface SemanticReplaceResult {
  kind: string;
  workTree: string;
  targetRelPath: string;
  sourcePath: string;
  oldSha256: string;
  newSha256: string;
  newSizeBytes: number;
  repackedStore?: boolean;
  fontFormat?: string;
  bootAnimDesc?: BootAnimDesc;
  completedAt: string;
}

export interface GAppsInspectResult {
  zipPath: string;
  zipSha256: string;
  fileSize: number;
  totalFiles: number;
  apkCount: number;
  permissionFiles: number;
  frameworkFiles: number;
  detectedRootMode: string;
  sampleEntries: string[];
}

export interface GAppsApplyResult {
  mode: string;
  zipPath: string;
  targetPath: string;
  filesApplied: number;
  outputSha256?: string;
  touchedPaths: string[];
  completedAt: string;
}

export interface GAppsExport {
  result: GAppsApplyResult;
  outputDir: string;
  reportDir: string;
}

export interface OdexStripResult {
  workTree: string;
  removedPaths: string[];
  freedBytes: number;
  completedAt: string;
}

export interface PayloadPartitionSummary {
  name: string;
  sizeBytes: number;
  opCount: number;
  codecs: string[];
  declaredSha256?: string;
}

export interface PayloadInspection {
  inputPath: string;
  containerKind: 'payload_bin' | 'ota_zip';
  fileSize: number;
  formatVersion: number;
  blockSize: number;
  minorVersion: number;
  partialUpdate?: boolean;
  isIncremental: boolean;
  incrementalReasons?: string[];
  incrementalNotice?: string;
  oldPartitionCount?: number;
  deltaOpCount?: number;
  deltaOpTypes?: string[];
  securityPatchLevel: string;
  hasMetadataSignature: boolean;
  hasPayloadSignature: boolean;
  dynamicPartitionMetadata?: {
    groups?: { name: string; size: number; partitionNames?: string[] }[];
    snapshotEnabled: boolean;
    vabcEnabled: boolean;
    vabcCompressionParam?: string;
  };
  partitions: PayloadPartitionSummary[];
  totalExtractedBytes: number;
}

export interface PayloadExtractedPartition {
  name: string;
  outputPath: string;
  sizeBytes: number;
  declaredSha256?: string;
  actualSha256: string;
  verified: boolean;
  elapsedMs: number;
  throughputMbs: number;
}

export interface PayloadExtractExport {
  report: {
    inputPath: string;
    containerKind: string;
    outputDir: string;
    xzDecoderMode: string;
    workers: number;
    partitions: PayloadExtractedPartition[];
    totalBytes: number;
    elapsedMs: number;
    overallThroughputMbs: number;
    completedAt: string;
  };
  outputDir: string;
  reportDir: string;
}

export interface PayloadStructureExport {
  result: {
    outputPath: string;
    outputSize: number;
    outputSha256: string;
    blockSize: number;
    partitionCount: number;
    partitions: PayloadPartitionSummary[];
    signedByVendorKey: boolean;
    signingLimitation: string;
    verified: boolean;
    completedAt: string;
  };
  outputDir: string;
  reportDir: string;
}

export interface ADBDeviceSummary {
  serial: string;
  state: string;
  product?: string;
  model?: string;
  device?: string;
}

export interface ADBPartitionMountInfo {
  mountPoint: string;
  filesystem: string;
  size: string;
  used: string;
  available: string;
  usePercent: string;
  mountFlags?: string;
}

export interface ADBDevicePropItem {
  key: string;
  value: string;
}

export interface ADBDeviceInfo {
  serial: string;
  backendUsed: string;
  model: string;
  brand: string;
  deviceCode: string;
  androidVersion: string;
  sdkVersion: string;
  buildFingerprint: string;
  securityPatch: string;
  bootloaderState: string;
  verifiedBootState: string;
  kernelVersion: string;
  dmesgAvailable: boolean;
  dmesgStatus: string;

  manufacturer?: string;
  marketName?: string;
  productName?: string;
  board?: string;
  osDisplayName?: string;
  incrementalVer?: string;
  buildType?: string;
  buildTags?: string;
  buildDate?: string;
  locale?: string;
  region?: string;
  timeZone?: string;

  selinuxMode?: string;
  vbmetaDigest?: string;
  vbmetaDeviceState?: string;
  abUpdate?: string;
  currentSlot?: string;
  dynamicPartitions?: string;
  superPartition?: string;
  trebleEnabled?: string;
  vndkVersion?: string;
  cryptoState?: string;
  cryptoType?: string;
  warrantyBit?: string;
  rootStatus?: string;
  shellUser?: string;

  cpuAbi?: string;
  cpuAbiList?: string;
  socPlatform?: string;
  socModel?: string;
  hardware?: string;
  cpuCores?: number;
  cpuHardwareInfo?: string;
  kernelFull?: string;
  uptime?: string;

  memTotal?: string;
  memAvailable?: string;
  swapTotal?: string;
  dataStorage?: string;
  partitions?: ADBPartitionMountInfo[];

  screenResolution?: string;
  screenDensity?: string;
  batteryLevel?: string;
  batteryStatus?: string;
  batteryTemp?: string;
  batteryVoltage?: string;
  batteryHealth?: string;
  ipAddresses?: string;
  systemAppCount?: string;
  userAppCount?: string;

  allPropsCount?: number;
  allProps?: ADBDevicePropItem[];
  collectedAt?: string;
}

export interface DeviceLogStatus {
  capturing: boolean;
  serial?: string;
  backend?: string;
  sourceFile?: string;
  totalLines: number;
  droppedLines: number;
  crashCount: number;
  lastError?: string;
}

export interface DeviceCrashMarker {
  lineId: number;
  timestamp: string;
  kind: string;
  tag: string;
  summary: string;
}

export interface DeviceBootFailureSegment {
  title: string;
  startLineId: number;
  endLineId: number;
  reason: string;
  lines: string[];
}

export interface SELinuxAllowRule {
  id: string;
  sourceContext: string;
  targetContext: string;
  tclass: string;
  permissions: string[];
  hitCount: number;
  ruleText: string;
  cilRuleText: string;
  category: 'camera_hal' | 'perf_hal' | 'general' | string;
  categoryLabel: string;
  sampleLine?: string;
  riskLevel?: 'low' | 'medium' | 'high' | string;
  riskNote?: string;
}

export interface BootTimelineStage {
  stageName: string;
  timestamp: string;
  offsetMs: number;
  deltaMs: number;
  lineId: number;
}

export interface SELinuxPolicyExtract {
  totalDenials: number;
  uniqueRules: number;
  cameraCount: number;
  perfCount: number;
  generalCount: number;
  rules: SELinuxAllowRule[];
  policyText: string;
  cilText: string;
  disclaimer: string;
}

export interface SELinuxPatchRequest {
  boardId?: string;
  cardId?: string;
  workTreeRoot: string;
  targetRelPath: string;
  format?: string;
  rules: SELinuxAllowRule[];
  selectedIds: string[];
}

export interface SELinuxPatchPreview {
  workTreeRoot: string;
  targetRelPath: string;
  targetAbsPath: string;
  format: 'cil' | 'te' | string;
  fileExists: boolean;
  selectedCount: number;
  addedCount: number;
  skippedDuplicateCount: number;
  addedStatements: string[];
  diffText: string;
  disclaimer: string;
}

export interface SELinuxPatchApplyResult {
  boardId: string;
  snapshotId: string;
  targetRelPath: string;
  targetAbsPath: string;
  format: string;
  addedCount: number;
  skippedDuplicateCount: number;
  diffText: string;
  disclaimer: string;
}

export interface SELinuxLogFileImport {
  filePath: string;
  extract: SELinuxPolicyExtract;
}

export interface PortingDiagnosticHint {
  id: string;
  severity: 'error' | 'warn' | 'info';
  title: string;
  hits: number;
  sampleLineId?: number;
  filterKeyword?: string;
  sampleLine: string;
  suggestion: string;
}

export interface ForceADBPresetSpec {
  id: 'coloros_15_16' | 'hyperos_2' | 'generic_userdebug' | 'ramdisk_rescue';
  name: string;
  scope: string;
  summary: string;
  warning: string;
  setProps: Record<string, string>;
  deleteKeys?: string[];
  needsCodename?: boolean;
}

export interface ForceADBApplyRequest {
  presetId: string;
  workTreeDir?: string;
  outputDir?: string;
  deviceCodename?: string;
  exportAsModule?: boolean;
  patchInitRc?: boolean;
  moduleName?: string;
}

export interface ForceADBApplyResult {
  presetId: string;
  mode: string;
  modifiedFiles?: string[];
  outputZipPath?: string;
  appliedKeys: string[];
  removedKeys?: string[];
  summary: string;
  securityNote: string;
}

export interface ForceADBLayerDiagnosis {
  status: 'ok' | 'prop_blocked' | 'gadget_blocked' | 'unknown';
  summary: string;
  checkedProps: Record<string, string>;
  findings?: string[];
  suggestions?: string[];
}

export interface DeviceLogAnalysis {
  totalLines: number;
  crashCount: number;
  bootCompleted: boolean;
  bootMilestones: string[];
  crashes: DeviceCrashMarker[];
  bootFailureSegments: DeviceBootFailureSegment[];
  portingDiagnostics?: PortingDiagnosticHint[];
  selinuxExtract?: SELinuxPolicyExtract;
  bootTimeline?: BootTimelineStage[];
}

export interface DeviceLogReplayResult {
  sourceFile: string;
  entries: LogEntry[];
  analysis: DeviceLogAnalysis;
  status: DeviceLogStatus;
}

export interface DeviceLogExportResult {
  outputPath: string;
  translated: boolean;
  totalLines: number;
  matchedLines: number;
}

export interface DeviceLogRetranslateResult {
  entries: LogEntry[];
  totalLines: number;
  translatedLines: number;
}

export interface LogDictMergeResult {
  entries: LogDictEntry[];
  addedCount: number;
}

export interface LogDictEntry {
  keyword: string;
  translation: string;
  category: string;
  match: 'substring' | 'regex';
}

export interface CheckpointStepRecord {
  key: string;
  label: string;
  status: 'pending' | 'completed' | 'failed' | 'skipped';
  outputPath?: string;
  sha256?: string;
  bytesWritten?: number;
  elapsedMs?: number;
  completedAt?: string;
  errorMessage?: string;
}

export interface TaskCheckpoint {
  schemaVersion: number;
  id: string;
  kind: string;
  title: string;
  inputPath: string;
  outputDir: string;
  status: 'in_progress' | 'interrupted' | 'failed' | 'completed';
  percent: number;
  completedCount: number;
  totalCount: number;
  resumedTimes: number;
  lastError?: string;
  createdAt: string;
  updatedAt: string;
  completedAt?: string;
  steps: CheckpointStepRecord[];
}

// ===== Wave 2 Feature DTOs =====

// 1. Global Drag-and-Drop Smart Routing
export interface DroppedFileAction {
  actionId: string;
  label: string;
  primary?: boolean;
}

export interface DroppedFileAnalysis {
  path: string;
  fileName: string;
  isDir: boolean;
  sizeBytes: number;
  detectedKind: string;
  pluginHint?: string;
  summary: string;
  actions: DroppedFileAction[];
}

// 2. Universal Systemless Module ZIP (Magisk / KernelSU / APatch)
export interface WorkTreeDiffEntry {
  relPath: string;
  status: string;
  sizeBytes: number;
  moduleDestPath: string;
}

export interface PropOverride {
  key: string;
  value: string;
  sourceFile?: string;
}

export interface WorkTreeDiffSummary {
  workTree: string;
  partition: string;
  addedCount: number;
  modifiedCount: number;
  entries: WorkTreeDiffEntry[];
  propChanges: PropOverride[];
}

export interface UniversalModuleRequest {
  workTree?: string;
  contextDir?: string;
  partition?: string;
  selectedRelPaths?: string[];
  propOverrides?: PropOverride[];
  replacePaths?: string[];
  moduleId?: string;
  moduleName?: string;
  version?: string;
  versionCode?: number;
  author?: string;
  description?: string;
  outputDir?: string;
}

export interface UniversalModuleResult {
  outputDir: string;
  zipPath: string;
  zipBytes: number;
  zipSha256: string;
  moduleId: string;
  overlayFiles: number;
  propCount: number;
  replaceCount: number;
  verifiedEntries: number;
}

// 3. vendor_boot v3/v4 & Visual fstab Patcher
export interface VendorRamdiskEntryInfo {
  index: number;
  name: string;
  type: number;
  typeName: string;
  offset: number;
  size: number;
  format: string;
  entryCount: number;
  boardId?: number[];
  extracted: boolean;
  extractedDir?: string;
  rawFile?: string;
  manifestFile?: string;
}

export interface VendorBootInfo {
  path: string;
  fileSize: number;
  sha256: string;
  headerVersion: number;
  headerSize: number;
  pageSize: number;
  kernelAddr?: number;
  ramdiskAddr?: number;
  vendorRamdiskSize: number;
  tagsAddr?: number;
  name?: string;
  cmdline?: string;
  dtbSize: number;
  dtbAddr?: number;
  vendorRamdiskTableSize?: number;
  vendorRamdiskTableEntryNum?: number;
  vendorRamdiskTableEntrySize?: number;
  bootconfigSize?: number;
  bootconfig?: string;
  ramdiskFormat: string;
  ramdiskFragments?: VendorRamdiskEntryInfo[];
  hasAvbFooter: boolean;
}

export interface VendorBootMeta {
  schemaVersion: number;
  info: VendorBootInfo;
  hasDtb: boolean;
  hasBootconfig: boolean;
  ramdiskExtracted: boolean;
  fragments?: VendorRamdiskEntryInfo[];
}

export interface VendorBootWorkDirSummary {
  workDir: string;
  projectName: string;
  engine?: string;
  headerVersion: number;
  pageSize: number;
  ramdiskCount: number;
  hasDtb: boolean;
  hasBootconfig: boolean;
  cmdline: string;
  bootconfig: string;
  fstabCount: number;
}

export interface VendorBootUnpackResult {
  workDir: string;
  metaPath?: string;
  ramdiskDir?: string;
  dtbPath?: string;
  bootconfigPath?: string;
  info: VendorBootInfo;
  fragments?: VendorRamdiskEntryInfo[];
}

export interface VendorBootRepackOptions {
  outputName?: string;
  engine?: string;
  cmdlineOverride?: string;
  clearCmdline?: boolean;
  bootconfigOverride?: string;
  useBootconfigOverride?: boolean;
  ramdiskFormat?: string;
  padToOriginal?: boolean;
  maxPartitionBytes?: number;
  blockOnOverflow?: boolean;
}

export interface VendorBootRepackResult {
  imagePath: string;
  imageBytes: number;
  imageSha256: string;
  headerVersion: number;
  cmdline?: string;
  bootconfig?: string;
  fragmentCount: number;
  padded: boolean;
  outputDir?: string;
  reportPath?: string;
  readbackInfo?: VendorBootInfo;
}

export interface FstabEntry {
  line: number;
  src: string;
  mountPoint: string;
  fsType: string;
  mountFlags: string;
  fsMgrFlags: string;
  hasAvb: boolean;
  hasEncryption: boolean;
}

export interface FstabFileInfo {
  path: string;
  relPath: string;
  entries: FstabEntry[];
  avbCount: number;
  encryptionCount: number;
  erofsCount: number;
  ext4Count: number;
}

export interface FstabPatchOptions {
  disableAvb: boolean;
  disableEncryption: boolean;
  convertFsFrom?: string;
  convertFsTo?: string;
  targetMountPoints?: string[];
  insertExt4Fallback?: boolean;
}

export interface FstabPatchResult {
  path: string;
  changedLines: number;
  backupPath: string;
  diffPreview: string[];
  updatedEntries: FstabEntry[];
}

// 4. sdat2img / img2sdat (.new.dat / .new.dat.br)
export interface TransferListInfo {
  version: number;
  totalBlocks: number;
  outputBytes: number;
  commandCount: number;
  newBlockCount: number;
  zeroBlockCount: number;
  eraseBlockCount: number;
  unsupportedOps?: string[];
  transferListPath: string;
  dataPath?: string;
  isBrotli: boolean;
}

export interface SdatToImgRequest {
  transferListPath?: string;
  dataPath?: string;
  zipPath?: string;
  partition?: string;
  outputPath?: string;
  brotliToolPath?: string;
}

export interface SdatToImgResult {
  partition: string;
  outputPath: string;
  outputDir?: string;
  outputBytes: number;
  blocksWritten: number;
  sha256: string;
  usedBrotli: boolean;
}

export interface ImgToSdatRequest {
  inputImagePath: string;
  outputDir?: string;
  partition: string;
  compressBrotli: boolean;
  brotliToolPath?: string;
}

export interface ImgToSdatResult {
  partition: string;
  transferListPath: string;
  newDatPath: string;
  brotliPath?: string;
  outputDir?: string;
  totalBlocks: number;
  nonZeroBlocks: number;
  outputBytes: number;
}

// 5. F2FS Read-Only Extract + Cross-FS EROFS <-> ext4
export interface F2FSInfo {
  sourcePath: string;
  volumeLabel: string;
  uuid: string;
  blockSize: number;
  blockCount: number;
  logicalBytes: number;
  rootIno: number;
  segmentCount: number;
  validBlocks: number;
}

export interface F2FSExtractResult {
  sourcePath: string;
  outputDir: string;
  filesExtracted: number;
  dirsExtracted: number;
  symlinksExtracted: number;
  bytesExtracted: number;
  info: F2FSInfo;
}

export type Ext4RepackRequest = Ext4RepackOptions;
export type ErofsRepackRequest = ErofsRepackOptions;

// 6. Optional Remote HTTP Range payload.bin
export interface RemoteExtractRequest {
  url: string;
  partitions: string[];
  outputDir?: string;
  workers?: number;
  xzToolPath?: string;
  httpTimeoutSec?: number;
  allowIncremental?: boolean;
}

export interface RemotePayloadExtractResult {
  url: string;
  containerKind: string;
  outputDir: string;
  reportDir?: string;
  xzDecoderMode: string;
  workers: number;
  partitions: PayloadExtractedPartition[];
  totalBytes: number;
  httpBytesTransferred: number;
  httpRequests: number;
  archiveTotalBytes: number;
  elapsedMs: number;
  reportJsonPath?: string;
  completedAt: string;
}

// 7. ADB Read-Only Installed Package Audit + UAD-ng Encyclopedia
export interface DevicePackageAuditItem {
  packageName: string;
  apkPath: string;
  isSystem: boolean;
  known: boolean;
  displayName?: string;
  ecosystem?: string;
  removalSafety: 'recommended' | 'advanced' | 'expert' | 'unsafe' | 'unknown' | string;
  descriptionZh?: string;
  impactWarningZh?: string;
  dependencies?: string[];
  suggestedReplacePath?: string;
}

export interface DevicePackageAuditReport {
  totalCount: number;
  systemCount: number;
  userCount: number;
  knownCount: number;
  recommendedCount: number;
  advancedCount: number;
  expertCount: number;
  unsafeCount: number;
  unknownCount: number;
  items: DevicePackageAuditItem[];
}

export interface SmartUnpackItem {
  sourceName: string;
  sourcePath?: string;
  parentName?: string;
  role: 'filesystem' | 'super' | 'boot' | 'vendor_boot' | 'f2fs' | 'vbmeta' | 'firmware' | string;
  partitionName?: string;
  filesystem?: string;
  workDir?: string;
  projectDir?: string;
  fileCount?: number;
  sizeBytes?: number;
  status: 'unpacked' | 'extracted_only' | 'skipped' | 'failed';
  message?: string;
}

export interface SmartUnpackResult {
  origin: string;
  sourceLabel: string;
  outputDir: string;
  total: number;
  unpackedCount: number;
  extractedCount: number;
  skippedCount: number;
  failedCount: number;
  penetratedSuper?: boolean;
  items: SmartUnpackItem[];
}

export type PortingColumnId = 'input' | 'decision' | 'modify' | 'output';
export type PortingType = 'same_brand' | 'cross_brand' | 'gsi' | 'blank';
export type PortingCardStatus = 'unconfigured' | 'configured' | 'running' | 'succeeded' | 'failed' | 'skipped';

export interface PortingCatalogEntry {
  type: string;
  defaultColumn: PortingColumnId;
  title: string;
  shortDesc: string;
  schemeStep?: string;
}

export interface PortingCardRunSummary {
  taskId?: string;
  startedAt?: string;
  finishedAt?: string;
  elapsedMs?: number;
  summary?: string;
  errorMessage?: string;
  errorCode?: string;
  changedFiles?: string[];
  missedRules?: string[];
  warnings?: string[];
  outputPaths?: string[];
}

export interface PortingCard {
  id: string;
  type: string;
  column: PortingColumnId;
  title: string;
  subtitle?: string;
  status: PortingCardStatus;
  enabled: boolean;
  note?: string;
  config: Record<string, unknown>;
  lastRun?: PortingCardRunSummary;
  snapshotId?: string;
}

export interface PortingBoardRunState {
  running: boolean;
  currentCardId?: string;
  failedCardId?: string;
  completedCount: number;
  totalEnabled: number;
  lastRunAt?: string;
  lastMessage?: string;
}

export interface PortingBoard {
  generation?: string;
  revision?: number;
  schemaVersion: number;
  id: string;
  name: string;
  portType: PortingType;
  author?: string;
  version: number;
  changeLog?: string[];
  donorModel?: string;
  targetModel?: string;
  createdAt: string;
  updatedAt: string;
  cards: PortingCard[];
  runState?: PortingBoardRunState;
  superBudgetBytes?: number;
  superUsedBytes?: number;
}

export interface PortingPartitionSpec {
  name: string;
  sizeBytes: number;
  filesystem?: string;
  inSuper: boolean;
  workTreeDir?: string;
  imagePath?: string;
}

export interface PortingInputInspection {
  sourcePath: string;
  kind: string;
  packageName: string;
  model?: string;
  version?: string;
  region?: string;
  systemFamily?: string;
  arch?: string;
  abType?: string;
  androidVersion?: string;
  filesystem?: string;
  totalBytes?: number;
  superBudgetBytes?: number;
  partitionCount: number;
  partitions: PortingPartitionSpec[];
  unpackedRoot?: string;
  isIncremental?: boolean;
  minorVersion?: number;
  partialUpdate?: boolean;
  incrementalReasons?: string[];
  incrementalNotice?: string;
}

export interface PortingPartitionDecisionRow {
  name: string;
  inSuper: boolean;
  donorSizeBytes?: number;
  donorFs?: string;
  baseSizeBytes?: number;
  baseFs?: string;
  action: 'donor' | 'base' | 'merge' | 'drop';
  estimatedBytes: number;
}

export interface PortingPartitionDecisionPlan {
  portType: PortingType;
  superBudgetBytes: number;
  superUsedBytes: number;
  overBudget: boolean;
  rows: PortingPartitionDecisionRow[];
}

export interface PortingPropDiffItem {
  group: string;
  key: string;
  donorValue?: string;
  baseValue?: string;
  kind: 'conflict' | 'donor_only' | 'base_only';
  suggestedChoice: 'donor' | 'base';
  choice: 'donor' | 'base' | 'custom' | 'delete';
  customValue?: string;
}

export interface PortingPropMergeReport {
  donorRoot: string;
  baseRoot: string;
  groups: string[];
  totalKeys: number;
  conflictCount: number;
  donorOnly: number;
  baseOnly: number;
  items: PortingPropDiffItem[];
}

export interface PortingFeatureDiffItem {
  category: string;
  file: string;
  name: string;
  donorValue?: string;
  baseValue?: string;
  kind: 'conflict' | 'donor_only' | 'base_only';
  choice: 'donor' | 'base' | 'disable';
}

export interface PortingFeatureDiffReport {
  donorRoot: string;
  baseRoot: string;
  totalItems: number;
  conflictCount: number;
  items: PortingFeatureDiffItem[];
}

export interface PortingValidationIssue {
  cardId: string;
  cardName: string;
  severity: 'error' | 'warn';
  message: string;
}

export interface PortingFilePatchRule {
  op:
    | 'copy_from_donor'
    | 'copy_external'
    | 'text_replace'
    | 'write_text'
    | 'delete_file'
    | 'delete_dir'
    | 'copy_dir'
    | 'move';
  sourcePath?: string;
  targetRel: string;
  findText?: string;
  replaceText?: string;
  content?: string;
}

export interface PortingVintfDiffItem {
  name: string;
  donorVersion?: string;
  baseVersion?: string;
  kind: 'conflict' | 'donor_only' | 'base_only';
}

export interface PortingVintfDiffReport {
  donorFiles: string[];
  baseFiles: string[];
  items: PortingVintfDiffItem[];
}

export interface PortingSnapshotEntry {
  targetPath: string;
  existedBefore: boolean;
  backupRelPath?: string;
}

export interface PortingSnapshotManifest {
  id: string;
  boardId: string;
  cardId: string;
  cardTitle: string;
  createdAt: string;
  summary?: string;
  entries: PortingSnapshotEntry[];
  restoredAt?: string;
}

export interface PortingHardwareCheckItem {
  key: string;
  label: string;
  status: 'ok' | 'warn' | 'untested';
  note?: string;
}

export interface PortingRecipe {
  format: string;
  schemaVersion: number;
  kind: 'board' | 'card';
  name: string;
  portType: PortingType;
  author?: string;
  version: number;
  changeSummary?: string;
  changeLog?: string[];
  donorModel?: string;
  targetModel?: string;
  exportedAt?: string;
  cards?: PortingCard[];
  singleCard?: PortingCard;
}

export interface PortingRecipeExportResult {
  recipe: PortingRecipe;
  json: string;
  shareText: string;
  board?: PortingBoard;
}

export interface PortingRecipeScriptWarning {
  cardTitle: string;
  column: string;
  enabled: boolean;
  command: string;
  workDir?: string;
}

export interface PortingRecipeDiffPreview {
  kind: 'board' | 'card';
  schemaVersion: number;
  recipeName: string;
  portType: PortingType;
  author?: string;
  version: number;
  changeSummary?: string;
  changeLog?: string[];
  donorModel?: string;
  targetModel?: string;
  cardCount: number;
  addedCards: string[];
  removedCards: string[];
  modifiedCards: string[];
  orderChanged: boolean;
  pathsToReselect: string[];
  scriptWarnings?: PortingRecipeScriptWarning[];
  warnings: string[];
}

export interface PortingPreset {
  id: string;
  aliasIds?: string[];
  category: string;
  categoryLabel: string;
  title: string;
  kind: 'execute' | 'prefill' | 'check' | 'hint';
  batch: number;
  scenario: string;
  sourceNote: string;
  caveat?: string;
  verifiedStatus: string;
  available: boolean;
  unavailableReason?: string;
  cards: PortingCard[];
}

export interface PortingPresetApplyResult {
  board: PortingBoard;
  appliedIds: string[];
  insertedCardIds: string[];
  warnings?: string[];
  summary: string;
}

export interface PortingDependencyAutofillPlan {
  targetRoot: string;
  donorRoot: string;
  scannedBinaries: number;
  rules: PortingFilePatchRule[];
  matchedCount: number;
  unresolved: string[];
  summary: string;
}

export interface SELinuxSecilcResult {
  toolFound: boolean;
  toolPath?: string;
  verified: boolean;
  policyPath: string;
  message: string;
  output?: string;
}

// ===== v2.0.0 Complementary Addon DTOs =====

export interface CompareModuleExportResult {
  zipPath: string;
  outputDir: string;
  zipBytes: number;
  zipSha256: string;
  overlayFiles: number;
  propCount: number;
  skippedPaths?: string[];
  summary: string;
}

export interface ComparePortingRuleExportItem {
  op: 'copy_from_donor' | 'delete_file' | string;
  targetRel: string;
}

export interface ComparePortingPropRuleItem {
  key: string;
  value: string;
  status: string;
  sourceFile: string;
}

export interface ComparePortingRuleBundle {
  fileRules: ComparePortingRuleExportItem[];
  propRules: ComparePortingPropRuleItem[];
  summary: string;
}

export interface SuperFitSimulation {
  partitionName: string;
  originalBytes: number;
  repackedBytes: number;
  deltaBytes: number;
  superTotalBytes: number;
  superUsedAfter: number;
  superFreeAfter: number;
  willOverflow: boolean;
  recommendErofs: boolean;
  summary: string;
}

export interface CrossFSFstabFixResult {
  fstabRootDir: string;
  matchedFiles: string[];
  changedLines: number;
  applied: boolean;
  summary: string;
}

export interface ExternalWorkTreeChange {
  relPath: string;
  status: 'added' | 'removed' | 'missing_context' | string;
  sizeBytes: number;
  hasFsConfig: boolean;
  hasSelinux: boolean;
  warning?: string;
}

export interface ExternalWorkTreeDiffReport {
  workTree: string;
  partition: string;
  totalScanned: number;
  addedCount: number;
  removedCount: number;
  unlabeledCount: number;
  items: ExternalWorkTreeChange[];
  summary: string;
}

export interface KernelModuleInfo {
  relPath: string;
  fileName: string;
  sizeBytes: number;
  vermagic?: string;
  license?: string;
  depends?: string;
  vermagicMatches: boolean;
  warning?: string;
}

export interface BootModulesReport {
  workDir: string;
  kernelBanner?: string;
  moduleCount: number;
  mismatchCount: number;
  modules: KernelModuleInfo[];
  summary: string;
}

export interface DTBOEntrySummary {
  index: number;
  id: number;
  rev: number;
  size: number;
  offset: number;
}

export interface DTBOInspection {
  path: string;
  fileBytes: number;
  magicValid: boolean;
  headerVersion: number;
  pageSize: number;
  entryCount: number;
  entries: DTBOEntrySummary[];
  summary: string;
}

export interface DebloatDependencyConflict {
  targetRelPath: string;
  targetPackage: string;
  severity: 'high' | 'warn' | string;
  referencedBy: string[];
  reason: string;
}

export interface DebloatDependencyReport {
  checkedCount: number;
  conflictCount: number;
  conflicts: DebloatDependencyConflict[];
  summary: string;
}

export interface PropQuickPreset {
  id: string;
  name: string;
  category: string;
  description: string;
  props: Record<string, string>;
}

export interface BootAnimBuildRequest {
  sourcePaths: string[];
  width?: number;
  height?: number;
  fps: number;
  loopForever: boolean;
  outputDir?: string;
  fileName?: string;
}

export interface BootAnimBuildResult {
  zipPath: string;
  outputDir: string;
  zipBytes: number;
  width: number;
  height: number;
  fps: number;
  frameCount: number;
  summary: string;
}

export interface ModuleTreePreview {
  moduleId: string;
  zipEntries: string[];
  warnings?: string[];
  summary: string;
}

export interface DebugFlagFinding {
  filePath: string;
  key: string;
  value: string;
  action: string;
  reason: string;
}

export interface DebugCleanReport {
  workTree: string;
  applied: boolean;
  findings: DebugFlagFinding[];
  modifiedFiles?: string[];
  summary: string;
}

export interface PreFlashCheckItem {
  id: string;
  category: string;
  status: 'green' | 'yellow' | 'red';
  title: string;
  detail: string;
  suggestion?: string;
}

export interface PreFlashAuditRequest {
  workTreeDir?: string;
  imagePaths?: string[];
  superBudgetBytes?: number;
  superUsedBytes?: number;
  fstabDir?: string;
  targetFs?: string;
  erofsCompressor?: string;
}

export interface PreFlashAuditReport {
  overallStatus: 'green' | 'yellow' | 'red';
  greenCount: number;
  yellowCount: number;
  redCount: number;
  items: PreFlashCheckItem[];
  summary: string;
}

export interface AVBSizeGuardResult {
  originalBytes: number;
  replacementBytes: number;
  deltaBytes: number;
  oversized: boolean;
  summary: string;
}

export interface BatchAVBPartitionUpdate {
  partition: string;
  replacementPath: string;
}

export interface WirelessADBRecord {
  addr: string;
  label: string;
  lastUsed: string;
}

export interface ELFDependencyEntry {
  binaryRelPath: string;
  arch: string;
  neededCount: number;
  missingLibs: string[];
  donorFound?: string[];
}

export interface ELFDependencyReport {
  targetRoot: string;
  donorRoot?: string;
  scannedBinaries: number;
  missingTotal: number;
  uniqueMissing: string[];
  entries: ELFDependencyEntry[];
  summary: string;
}

export interface DropRecommendation {
  path: string;
  matchedSchemes: string[];
  suggestedPlugin?: string;
  reason: string;
}

export interface SchemeBatchItemResult {
  inputPath: string;
  status: 'succeeded' | 'failed';
  message: string;
  elapsedMs: number;
}

export interface SchemeBatchReport {
  schemeId: string;
  total: number;
  succeeded: number;
  failed: number;
  items: SchemeBatchItemResult[];
  reportPath: string;
}

export interface WorkspaceArchiveResult {
  archivedCount: number;
  freedBytes: number;
  summary: string;
}

export interface RecentFileItem {
  kind: string;
  path: string;
  name: string;
  lastUsed: string;
}

export interface ExternalToolStatus {
  name: 'magiskboot' | 'aapt2' | 'apksigner' | 'zipalign' | 'secilc';
  displayName: string;
  role: string;
  found: boolean;
  path?: string;
  configuredPath?: string;
  source: 'configured' | 'external_dir' | 'android_sdk' | 'path' | 'missing';
  recommendedDir: string;
  hint: string;
}

export interface APKProcessRequest {
  mode: 'sign_only' | 'compile_and_sign';
  baseApk?: string;
  resDir?: string;
  manifestPath?: string;
  frameworkApk?: string;
  outputApk?: string;
  outputDir?: string;
  align: boolean;
  keystorePath: string;
  keystorePass: string;
  keyAlias?: string;
  keyPass?: string;
}

export interface APKProcessResult {
  outputApk: string;
  outputBytes: number;
  outputSha256: string;
  aapt2Used: boolean;
  aligned: boolean;
  verified: boolean;
  verifySummary: string;
  certSummary?: string;
  warnings?: string[];
  toolPaths?: Record<string, string>;
}

export interface APKVerifyResult {
  apkPath: string;
  verified: boolean;
  verifySummary: string;
  certSummary?: string;
  apksignerPath: string;
}
