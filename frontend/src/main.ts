import './style.css';
import { Backend } from './bridge/backend';
import { ExclusiveOpGuard, PortingSaveCoordinator } from './portingSync';
import { ReusableLogViewer } from './components/LogViewer';
import { PropEditor } from './components/PropEditor';
import {
  applyMonetThemeToDocument,
  computeMonetTheme,
  markUserChosenTheme,
  type ResolvedMonetTheme,
} from './theme/monet';
import {
  bindIdePanelEvents,
  renderIdeBottomConsoleHtml,
  renderIdeLeftTreeHtml,
  renderIdeRightInspectorHtml,
  renderIdeTopBarHtml,
  renderIdeWorkspaceTabsHtml,
} from './ide/idePanels';
import type {
  ADBDeviceInfo,
  ADBDeviceSummary,
  ArchiveHashExport,
  FactoryChecksumAuditResult,
  AVBImageInspection,
  AVBSignResult,
  AVBSigningKey,
  AVBSizeGuardResult,
  AVBTrustAnchor,
  AVBTrustAudit,
  BatchAVBPartitionUpdate,
  BootAnimBuildResult,
  BootImageInfo,
  BootModulesReport,
  BootRepackExport,
  BootWorkDirSummary,
  BootstrapState,
  CloseRequestEvent,
  CompareModuleExportResult,
  CompatPreflightReport,
  CompositeBatchExport,
  CompositeExport,
  CompositeReplaceExport,
  CompositeScan,
  DataCleanupSummary,
  DebloatChecklistExport,
  DebloatDependencyReport,
  DebloatPreset,
  DebugCleanReport,
  DeviceLogAnalysis,
  EnforcingSwitchDiffPlan,
  ErofsAlgoReport,
  FlashTemplateBundle,
  FlashTemplateOptions,
  FstabConsistencyReport,
  KnowledgeEntry,
  KnowledgeSearchResult,
  DeviceLogStatus,
  DevicePackageAuditReport,
  DiagnosticBundlePreview,
  DropRecommendation,
  DroppedFileAnalysis,
  DTBOInspection,
  ELFDependencyReport,
  ErofsRepackResult,
  Ext4LayoutResult,
  Ext4RepackResult,
  ExternalWorkTreeDiffReport,
  F2FSInfo,
  FastbootExport,
  FastbootImage,
  FastbootPreview,
  FastbootProject,
  FastbootProjectBaseline,
  FastbootProjectSummary,
  FastbootRepackResult,
  FileContentDiff,
  SELinuxPatchApplyResult,
  SELinuxPatchPreview,
  APKVerifyResult,
  ExternalToolStatus,
  ForceADBApplyResult,
  ForceADBLayerDiagnosis,
  ForceADBPresetSpec,
  FstabFileInfo,
  FstabPatchResult,
  GAppsInspectResult,
  GlobalSettings,
  LogDictEntry,
  LogEntry,
  LogFilter,
  LogLevel,
  ModuleTreePreview,
  PartitionWorkTreeSummary,
  PayloadInspection,
  PluginWorkspaceInfo,
  PortingBoard,
  PortingCard,
  PortingCatalogEntry,
  PortingColumnId,
  PortingPreset,
  PortingRecipeDiffPreview,
  PortingRecipeExportResult,
  PortingSnapshotManifest,
  PortingType,
  PreFlashAuditReport,
  PropAlignResult,
  PropOverride,
  PropOverrideChainReport,
  PublicError,
  QuickImageSummary,
  RecentFileItem,
  ROMInfo,
  RecipeCompatibilityReport,
  RecipeEntry,
  RecipePropEditRule,
  ReleaseNotesExportBundle,
  RootInjectExport,
  SchemeCatalogMeta,
  SchemeDocument,
  SchemeDryRunReport,
  SchemeEntry,
  SchemeMatchResult,
  SchemeRunCommandsInspection,
  StructuredReleaseNotes,
  VintfAlignPatchPlan,
  VintfAlignReport,
  SELinuxEnforcingPatchPlan,
  SELinuxEnforcingSession,
  SELinuxEvaluatedCandidate,
  SELinuxPolicyExtract,
  SelfCheckReport,
  SharedBlocksRepairResult,
  SmartUnpackItem,
  SmartUnpackResult,
  StagedUpdate,
  SuperFitSimulation,
  SuperRepackResult,
  TaskCheckpoint,
  TaskSnapshot,
  TransferListInfo,
  UpdateCheckResult,
  VendorBootBudgetReport,
  VendorBootInfo,
  VendorBootWorkDirSummary,
  WirelessADBRecord,
  WorkTreeDiffSummary,
  WorkTreeResourceScan,
  WorkspaceStorageSummary,
} from './types/models';
import {
  FEATURE_DIRECTORY,
  PROJECT_SUBTABS,
  SECTION_TOOLS,
  type BrowserPage,
  type NavZone,
  type ProjectSubTab,
} from './ui/catalog';
import {
  describeAVBFlags,
  describeFlashScript,
  esc,
  formatBytes,
  renderLiveTaskBanner,
  renderROMInfoSummary,
  formatTaskProgressMeta,
  taskStatusLabel,
} from './ui/format';
import {
  renderAVBOverview,
  renderFastbootBaseline,
  renderFastbootProjectBaseline,
  renderHashAudit,
  renderTrustAudit,
} from './ui/avbRenderers';
import {
  buildFooterInnerHtml,
  renderAlertsHtml,
  renderCloseConfirmDialogHtml,
  renderDiagnosticExportDialogHtml,
  renderFactoryDialogHtml,
  renderNewVersionDialogHtml,
  renderResetDialogHtml,
  renderUpdateApplyDialogHtml,
} from './ui/dialogs';
import {
  createInitialFeedbackDraft,
  renderFeedbackModalHtml,
  saveIncludeLogsPref,
  type FeedbackDraftState,
} from './ui/feedbackModal';
import { ONBOARDING_STEPS, renderOnboardingModalHtml, type OnboardingModalState } from './ui/onboardingModal';
import { flushUserActionsNow, installGlobalUserActionTracker, recordUserAction } from './utils/userActionLogger';
import { bindDeviceLogEvents, renderDeviceLogZone } from './zones/deviceLog';
import { bindPortingEvents, renderPortingZone } from './zones/porting';
import {
  bindCompatPreflightEvents,
  bindPropOverrideChainEvents,
  bindSchemeCommandConfirmModalEvents,
  renderCompatPreflightCard,
  renderPropOverrideChainCard,
  renderSchemeCommandConfirmModalHtml,
} from './zones/proPanels';
import { bindSchemesEvents, renderSchemesZone } from './zones/schemes';
import { bindSettingsEvents, renderSettingsZone } from './zones/settings';
import {
  bindAPKToolsEvents,
  bindForceADBEvents,
  bindProjectsEditEvents,
  renderAPKToolsCard,
  renderDebloatCard,
  renderForceADBCard,
  renderRecipeCard,
  renderRootInjectCard,
  renderSemanticSuiteCard,
  renderSysModuleCard,
} from './zones/projectsEdit';
import {
  bindProjectsWorkbenchEvents,
  renderCheckpointAndAuditCard,
  renderComparison,
  renderPayloadCard,
  renderPluginHostCard,
  renderROMLookupCard,
  renderSdatCard,
  renderWorkspaceStorageCard,
} from './zones/projectsWorkbench';
import {
  bindPartitionsStudioEvents,
  renderActiveStudioTasksBanner,
  renderBootStudioCard,
  renderPartitionStudioCard,
  renderSuperStudioCard,
} from './zones/partitionsStudio';

export interface FastbootMemberClassification {
  role: 'super' | 'boot' | 'vendor_boot' | 'vbmeta' | 'filesystem' | 'firmware';
  badgeLabel: string;
  badgeClass: string;
  unpackable: boolean;
  directBtnLabel: string;
}

export function classifyFastbootMember(
  img: Pick<FastbootImage, 'name' | 'sparse' | 'filesystem'>,
): FastbootMemberClassification {
  const name = (img.name || '').toLowerCase();
  if (name === 'super.img' || /^super\.img\.\d+$/i.test(name)) {
    return {
      role: 'super',
      badgeLabel: '动态分区容器',
      badgeClass: 'of-badge-scheme',
      unpackable: true,
      directBtnLabel: '穿透解包 super',
    };
  }
  if (/^vendor_boot(_[ab])?\.img$/i.test(name)) {
    return {
      role: 'vendor_boot',
      badgeLabel: 'VendorBoot / fstab',
      badgeClass: 'of-badge-scheme',
      unpackable: true,
      directBtnLabel: '直接拆包 vendor_boot',
    };
  }
  if (/^(boot|init_boot|recovery)(_[ab])?\.img$/i.test(name)) {
    return {
      role: 'boot',
      badgeLabel: 'Boot / Ramdisk',
      badgeClass: 'of-badge-scheme',
      unpackable: true,
      directBtnLabel: '直接拆包 Boot',
    };
  }
  if (/^vbmeta(_.*)?\.img$/i.test(name)) {
    return {
      role: 'vbmeta',
      badgeLabel: 'AVB 校验头',
      badgeClass: 'of-badge-global',
      unpackable: false,
      directBtnLabel: '',
    };
  }
  const fs = (img.filesystem || '').toLowerCase();
  if (
    fs === 'ext4' ||
    fs === 'erofs' ||
    (img.sparse &&
      /^(system|vendor|product|odm|system_ext|mi_ext|cust|my_.*|userdata|metadata)(_[ab])?\.img$/i.test(name))
  ) {
    return {
      role: 'filesystem',
      badgeLabel: `文件系统 (${fs ? fs.toUpperCase() : 'Sparse'})`,
      badgeClass: 'of-badge-project',
      unpackable: true,
      directBtnLabel: '直接解包',
    };
  }
  return {
    role: 'firmware',
    badgeLabel: '底层固件',
    badgeClass: 'of-badge-global',
    unpackable: false,
    directBtnLabel: '',
  };
}

export class OmniForgeApp {
  public state: BootstrapState | null = null;
  public monet: ResolvedMonetTheme | null = null;
  public activeZone: NavZone = 'projects';
  public projectTab: ProjectSubTab = 'overview';
  public sidebarCollapsed = false;
  public activeToolByTab: Record<Exclude<ProjectSubTab, 'overview'>, string> = {
    packages: 'mod-fastboot',
    partitions: 'mod-unpack',
    edit: 'mod-prop',
    verify: 'mod-avb',
    plugins: 'mod-plugins',
  };
  public featureSearchQuery = '';
  public featureSearchActiveIdx = 0;
  public highlightedAnchor = '';
  public bannerError: PublicError | null = null;
  public bannerNotice: string | null = null;
  public startupNotice: string | null = null;
  private bannerNoticeTimer: number | null = null;
  private bannerNoticeLeaveTimer: number | null = null;
  private bannerNoticeSeq = 0;
  private alertAnimatePending = false;
  public showResetConfirm = false;
  public showFactoryConfirm = false;
  public closePrompt: CloseRequestEvent | null = null;
  public closePromptRemember = false;
  public factoryResetting = false;
  public factoryError = '';
  public factoryConfirmText = '';
  public diagExportPreview: DiagnosticBundlePreview | null = null;
  public diagExportFilter: LogFilter | null = null;
  public diagExporting = false;
  public updateChecking = false;
  public updateCheck: UpdateCheckResult | null = null;
  public stagedUpdate: StagedUpdate | null = null;
  public showUpdateApplyConfirm = false;
  public updateApplying = false;
  public dataCleanupSummary: DataCleanupSummary | null = null;
  public dataCleanupBusy = false;
  public portingCatalog: PortingCatalogEntry[] = [];
  public portingBoards: PortingBoard[] = [];
  public portingActiveBoardId = '';
  public devRefreshSeq = 0;
  public devCaptureSeq = 0;
  public fastbootOpenSeq = 0;
  public compareInspectSeq = 0;
  public portingSelectedCardId = '';
  public portingAddPickerCol: PortingColumnId | null = null;
  public portingConfirmDeleteId = '';
  public readonly busyOps = new ExclusiveOpGuard();
  public readonly portingSync: PortingSaveCoordinator = new PortingSaveCoordinator({
    getBoards: () => this.portingBoards,
    setBoards: (boards) => {
      this.portingBoards = boards;
    },
    getActiveBoardId: () => this.portingActiveBoardId,
    saveToBackend: (board) => Backend.savePortingBoard(board),
    onSaveError: (_board, error, notify) => {
      if (error) {
        this.showError(error);
      } else if (notify) {
        this.showError({ code: 'OF-SAVE', userMessage: '保存移植看板失败，未保存的改动已保留。' });
      }
    },
    onSaveSuccess: (savedBoard, notify) => {
      if (notify) {
        this.showNotice(`已保存移植看板「${savedBoard.name}」。`);
      } else if (this.activeZone === 'porting') {
        if (this.isTextEntryElement(document.activeElement) || this.imeComposing) {
          this.pendingRenderAfterTyping = true;
        } else {
          this.render();
        }
      }
    },
    scheduleAutoSave: (boardId: string) => this.schedulePortingAutoSave(boardId),
    cancelAutoSaveTimer: (boardId?: string) => {
      if (boardId) {
        const timer = this.portingAutoSaveTimers.get(boardId);
        if (timer !== undefined) {
          window.clearTimeout(timer);
          this.portingAutoSaveTimers.delete(boardId);
        }
      } else {
        for (const [, timer] of this.portingAutoSaveTimers) {
          window.clearTimeout(timer);
        }
        this.portingAutoSaveTimers.clear();
      }
    },
  });
  public get portingDirty(): boolean {
    return this.portingSync.isActiveDirty();
  }
  public get portingSaving(): boolean {
    return this.portingSync.isSaving;
  }
  public markPortingBoardDirty(boardId?: string): void {
    const id = boardId || this.portingActiveBoardId;
    if (!id) return;
    this.portingSync.markDirty(id);
  }
  public ideRightCollapsed = false;
  public ideConsoleOpen = true;
  public ideConsoleLevel: 'ALL' | 'INFO' | 'WARN' | 'ERROR' | 'DEBUG' = 'ALL';
  public ideTreeFilter = '';
  public ideLeftWidth = 252;
  public ideRightWidth = 310;
  private globalConsoleLogs: LogEntry[] = [];

  // v2.0.0 Complementary Addons UI state
  public readonly compareSelectedPaths = new Set<string>();
  public compareExportResult: CompareModuleExportResult | null = null;
  public dtboInspect: DTBOInspection | null = null;
  public externalDiffReport: ExternalWorkTreeDiffReport | null = null;
  public superFitResult: SuperFitSimulation | null = null;
  public bootModulesReport: BootModulesReport | null = null;
  public debloatDepsReport: DebloatDependencyReport | null = null;
  public sysModTreePreview: ModuleTreePreview | null = null;
  public bootAnimSources: string[] = [];
  public bootAnimFPS = 30;
  public bootAnimLoop = true;
  public bootAnimResult: BootAnimBuildResult | null = null;
  public debugCleanReport: DebugCleanReport | null = null;
  public preFlashAuditReport: PreFlashAuditReport | null = null;
  public avbSizeGuardResult: AVBSizeGuardResult | null = null;
  public avbBatchQueue: BatchAVBPartitionUpdate[] = [];
  public savedWirelessADB: WirelessADBRecord[] = [];
  public portingSnapshotBarOpen = false;
  public portingSnapshots: PortingSnapshotManifest[] = [];
  public portingELFReport: ELFDependencyReport | null = null;
  public droppedFileRecommendation: DropRecommendation | null = null;
  public recentFiles: RecentFileItem[] = [];
  public portingUndoStack: Array<{ before: PortingBoard; after: PortingBoard }> = [];
  public portingRedoStack: Array<{ before: PortingBoard; after: PortingBoard }> = [];
  public portingPropGroupFilter = '';
  public portingPropSearch = '';
  public portingPropConflictsOnly = false;
  public portingPropLimit = 100;
  public portingFeatureSearch = '';
  public portingFeatureLimit = 100;
  public portingTemplatePickerOpen = false;
  public portingShareModalOpen = false;
  public portingShareTab: 'export' | 'import' = 'export';
  public portingShareAuthor = '';
  public portingShareSummary = '';
  public portingLastExport: PortingRecipeExportResult | null = null;
  public portingImportRawText = '';
  public portingImportPreviewRawText = '';
  public portingImportPreviewSeq = 0;
  public portingImportPreview: PortingRecipeDiffPreview | null = null;
  public portingImportScriptConfirmed = false;
  public portingImportTargetCol: PortingColumnId = 'modify';
  public portingPresetsOpen = false;
  public portingPresets: PortingPreset[] = [];
  public portingPresetsSelectedIds = new Set<string>();
  public portingPresetsCategory = 'ALL';
  public portingPresetsSearch = '';
  public portingCardSearch = '';
  public portingComboMenuOpen = false;
  public portingLogDrawerOpen = false;
  public feedbackDraft: FeedbackDraftState = createInitialFeedbackDraft();
  public onboardingState: OnboardingModalState = {
    open: false,
    stepIndex: 0,
    checkOnStartup: true,
    autoPromptOnNewVersion: true,
    saving: false,
  };
  public newVersionPromptOpen = false;
  private pendingUpdatePrompt = false;
  private periodicUpdateTimer: number | null = null;
  private readonly shownSessionNotices = new Set<string>();
  public compatPreflightReport: CompatPreflightReport | null = null;
  public compatPreflightDonor = '';
  public compatPreflightBase = '';
  public compatPreflightBusy = false;
  public propChainReport: PropOverrideChainReport | null = null;
  public propChainRoot = '';
  public propChainFilter = '';
  public propChainConflictsOnly = true;
  public propChainAlignMode: 'base' | 'donor' | 'manual' = 'base';
  public propChainDonorRoot = '';
  public propChainAlignPreview: PropAlignResult | null = null;
  public propChainManualText = '';
  public propChainBusy = false;
  // Phase 2 state (REQ-01, REQ-03, REQ-07)
  public seEnfWorkTree = '';
  public seEnfTargetRelPath = 'etc/selinux/plat_sepolicy.cil';
  public seEnfFormat: 'cil' | 'te' = 'cil';
  public seEnfCandidates: SELinuxEvaluatedCandidate[] = [];
  public seEnfSelectedIds = new Set<string>();
  public seEnfActionOverrides: Record<string, 'allow' | 'dontaudit'> = {};
  public seEnfPatchPlan: SELinuxEnforcingPatchPlan | null = null;
  public seEnfSession: SELinuxEnforcingSession | null = null;
  public seEnfSwitchDiff: EnforcingSwitchDiffPlan | null = null;
  public seEnfBusy = false;
  public sharedBlocksRepairResult: SharedBlocksRepairResult | null = null;
  public sharedBlocksRepairBusy = false;
  public erofsAlgoReport: ErofsAlgoReport | null = null;
  public fstabInsertExt4Fallback = true;
  public fstabConsistencyReport: FstabConsistencyReport | null = null;
  public vendorBootBudget: VendorBootBudgetReport | null = null;
  public vendorBootMaxBytes = 0;
  public vendorBootBlockOnOverflow = true;
  // Phase 3 state (REQ-05, REQ-06, REQ-08, REQ-09)
  public vintfPanelOpen = false;
  public vintfDonorRoot = '';
  public vintfBaseRoot = '';
  public vintfFileFilter = '';
  public vintfIfaceFilter = '';
  public vintfAlignReport: VintfAlignReport | null = null;
  public vintfSelections: Record<string, 'donor' | 'base' | 'ignore'> = {};
  public vintfPatchPlan: VintfAlignPatchPlan | null = null;
  public vintfBusy = false;
  public kbQuery = '';
  public kbResult: KnowledgeSearchResult | null = null;
  public kbCache: KnowledgeEntry[] = [];
  public kbOpen = false;
  public approvedRunCommandPairs = new Set<string>();
  public pendingCmdConfirmModal: {
    title: string;
    inspection: SchemeRunCommandsInspection;
    onConfirm: (approvedHashes: string[]) => Promise<void>;
  } | null = null;
  public releaseNotesProOpen = false;
  public releaseNotesDraft: StructuredReleaseNotes | null = null;
  public releaseNotesBundle: ReleaseNotesExportBundle | null = null;
  // Phase 4 state (REQ-10)
  public flashTemplatesOpen = false;
  public flashTemplateOpts: FlashTemplateOptions = {
    ab: true,
    dynamicPartitions: true,
    vendor: 'generic',
    includeWipe: false,
  };
  public flashTemplateBundle: FlashTemplateBundle | null = null;
  private portingLogs: LogEntry[] = [];
  private readonly portingAutoSaveTimers = new Map<string, number>();
  public tarTool = '';
  public unpackOutputRoot = '';
  public compositeSelection = { scanId: '', indices: new Set<number>() };
  public compositeSubmitting = false;
  public fastbootSource = '';
  public fastbootPreviewId = '';
  public readonly fastbootMarks = new Set<string>();
  public fastbootPenetrateSuper = true;
  public fastbootSmartUnpackSubmitting = false;
  public fastbootImportSubmitting = false;
  public fastbootProjects: FastbootProjectSummary[] = [];
  public fastbootProject: FastbootProject | null = null;
  public fastbootBaseline: FastbootProjectBaseline | null = null;
  public fastbootAuditSubmitting = false;
  public readonly fastbootReplacements = new Map<string, string>();
  public fastbootExportFormat: 'fastboot_tgz' | 'fastboot_script' | null = null;
  public settingsSaveChain: Promise<void> = Promise.resolve();
  public avbTrustAnchor: AVBTrustAnchor | null = null;
  public avbSignSource = '';
  public avbSignPayload = '';
  public sparseFooter = false;
  public avbSignMode: 'vbmeta' | 'footer' | 'update' = 'vbmeta';
  public avbSignFlags: 'keep' | '0' | '1' | '2' | '3' = 'keep';
  public avbSignPreviewId = '';
  public chainAnchor: AVBTrustAnchor | null = null;
  public avbSignPartition = '';
  public avbSigningKey: AVBSigningKey | null = null;
  public storedAVBKeys: AVBSigningKey[] = [];
  public removingAVBKey = '';
  public fastbootTrustResult: AVBTrustAudit | null = null;
  public superSource = '';
  public superSlot = '0';
  public superPreviewId = '';
  public readonly superSelectedExtract = new Set<string>();
  public readonly superMultiReplacements = new Map<string, string>();
  public superSparseMode: 'keep' | 'raw' | 'sparse' = 'keep';
  public superAllowResize = false;

  // Guided Unpack / Repack Studio state
  public studioWorkTree = '';
  public studioWorkTreeManual = false;
  public studioManualFilesystem = '';
  public studioManualPartition = '';
  public studioQuickInspect: QuickImageSummary | null = null;
  public repackSparseMode: 'keep' | 'raw' | 'sparse' = 'keep';
  public ext4SizeMode: 'keep' | 'auto' | 'custom' = 'keep';
  public ext4AutoMarginMiB = 32;
  public ext4CustomSizeMiB = 512;
  public erofsCompressor = '';
  public erofsPCluster = 0;
  public repackOutName = '';
  public bootWorkDirs: BootWorkDirSummary[] = [];
  public selectedBootWorkDir = '';
  public bootRepackCmdline = '';
  public bootRepackClearCmdline = false;
  public bootRepackRamdiskFmt = 'keep';
  public bootRepackPadOriginal = true;

  // Interactive 3-tier priority inspector & Phase 2 Scheme Manager state (in Schemes zone)
  public demoSchemeEnabled = false;
  public demoProjectEnabled = false;
  public schemes: SchemeEntry[] = [];
  public schemeCatalog: SchemeCatalogMeta | null = null;
  public selectedSchemeId = '';
  public schemeEditorMode: 'form' | 'yaml' = 'form';
  public schemeDraftYaml = '';
  public schemeDraftDoc: SchemeDocument | null = null;
  public schemeStepParamDrafts: Record<number, string> = {};
  public schemeValidationNotice = '';
  public schemeValidationError = '';
  public schemeDryRunReport: SchemeDryRunReport | null = null;
  public schemeDryRunModel = 'polaris';
  public schemeDryRunVersion = 'V12.5.1.0';
  public schemeDryRunPartitions = 'boot, cust, vendor';
  public schemeRunInputPath = '';
  public schemeRunModel = '';
  public schemeRunVersion = '';
  public schemeRunPartitions = '';
  public schemeMatchFeatures = 'images/, flash_all.bat';
  public schemeMatchModel = 'polaris';
  public schemeMatchVersion = 'V12.5.1.0';
  public schemeMatchResult: SchemeMatchResult | null = null;
  public deletingSchemeId = '';
  public workspaceStorage: WorkspaceStorageSummary | null = null;
  public deletingWorkspacePath = '';
  public compareMode: 'directory' | 'archive' = 'archive';
  public comparePaths = ['', ''];
  public compareId = '';
  public comparePending = false;
  public compareCategoryFilter = 'all';
  public compareStatusFilter: 'all' | 'added' | 'modified' | 'removed' = 'all';
  public compareKeyword = '';
  public compareInspectPath = '';
  public compareInspectLoading = false;
  public compareInspectDiff: FileContentDiff | null = null;
  public externalTools: ExternalToolStatus[] = [];
  public bootEngine: 'builtin' | 'magiskboot' = 'builtin';
  public apkToolMode: 'sign_only' | 'compile_and_sign' = 'sign_only';
  public apkBasePath = '';
  public apkResDir = '';
  public apkManifestPath = '';
  public apkFrameworkPath = '';
  public apkKeystorePath = '';
  public apkKeystorePass = '';
  public apkKeyAlias = '';
  public apkKeyPass = '';
  public apkAlign = true;
  public apkVerifyResult: APKVerifyResult | null = null;
  public selinuxRawLogDraft = '';
  public selinuxDiffPreview: SELinuxPatchPreview | null = null;
  public selinuxLastApply: SELinuxPatchApplyResult | null = null;
  public selinuxDiscoveredFiles: string[] = [];
  public forceADBPresets: ForceADBPresetSpec[] = [];
  public forceADBPresetId = 'coloros_15_16';
  public forceADBWorkTree = '';
  public forceADBRamdiskDir = '';
  public forceADBCodename = '';
  public forceADBExportModule = true;
  public forceADBPatchInitRc = false;
  public forceADBModuleName = '';
  public forceADBBusy = false;
  public forceADBResult: ForceADBApplyResult | null = null;
  public devSELinuxExtract: SELinuxPolicyExtract | null = null;
  public devForceADBDiag: ForceADBLayerDiagnosis | null = null;
  public devForceADBDiagBusy = false;
  public romLookupInput = '';
  public romLookupResult: ROMInfo | null = null;
  public nameTemplateDraft: string | null = null;
  public templatePreviewText = '';
  public debloatScanId = '';
  public debloatWorkTree = '';
  public debloatFilter = '';
  public debloatRiskFilter: 'all' | 'low' | 'unknown' | 'high' = 'all';
  public fastbootImageFilter = '';
  public browseFilter = '';
  public propForceSwitch = false;
  public debloatMode: 'module' | 'remove' = 'module';
  public readonly debloatSelected = new Set<string>();
  public debloatRemoveConfirmed = false;
  public debloatLastChecklist: DebloatChecklistExport | null = null;
  public debloatPresets: DebloatPreset[] = [];
  public selectedDebloatPresetId = '';
  public debloatPresetNameDraft = '';
  public recipes: RecipeEntry[] = [];
  public selectedRecipeId = '';
  public recipeDraftName = '';
  public recipeDraftDesc = '';
  public recipeDraftWorkTree = '';
  public recipeDraftPropFile = 'build.prop';
  public recipeDraftPropKey = '';
  public recipeDraftPropVal = '';
  public recipeDraftPropDelete = false;
  public recipeDraftPropRules: RecipePropEditRule[] = [];
  public recipeIncludeDebloat = true;
  public recipeReplayTarget = '';
  public recipeCompat: RecipeCompatibilityReport | null = null;
  public batchRemoveScope = '';
  public recipeConfirmRemove = false;
  public deletingRecipeId = '';
  public partitionWorkTrees: PartitionWorkTreeSummary[] = [];
  public readonly batchReplayTargets = new Set<string>();
  public batchExtraTargets: string[] = [];
  public pluginWorkspace: PluginWorkspaceInfo | null = null;
  public selectedPluginId = '';
  public pluginTaskType = 'inspect';
  public pluginInputPath = '';
  public pluginParamsJson = '';
  public rootProvider: 'magisk' | 'kernelsu' | 'apatch' = 'magisk';
  public rootBootPath = '';
  public rootBootInfo: BootImageInfo | null = null;
  public rootPayloadPath = '';
  public rootAuxLKMPath = '';
  public rootKPToolsPath = '';
  public rootSuperKey = '';
  public rootKeepVerity = true;
  public rootKeepForceEncrypt = true;
  public rootPatchVBMeta = false;
  public rootRecoveryMode = false;
  public rootPreserveSize = true;
  public semanticWorkTree = '';
  public semanticScan: WorkTreeResourceScan | null = null;
  public semanticBootAnimStoreOnly = true;
  public semanticGAppsZip = '';
  public semanticGAppsInfo: GAppsInspectResult | null = null;
  public semanticGAppsMode: 'module' | 'inject' = 'module';
  public semanticOdexSelected = new Set<string>();
  public semanticNotice = '';
  public payloadInputPath = '';
  public payloadInspect: PayloadInspection | null = null;
  public payloadSelectedParts = new Set<string>();
  public payloadXZToolPath = '';
  public payloadStructInputs: string[] = [];
  public devBackend: 'adb_server_tcp' | 'adb_cli' = 'adb_server_tcp';
  public devADBPath = '';
  public devServerAddr = '127.0.0.1:5037';
  public devDevices: ADBDeviceSummary[] = [];
  public devSelectedSerial = '';
  public devInfo: ADBDeviceInfo | null = null;
  public devFilterSpec = '';
  public devWirelessAddr = '';
  public devWirelessCode = '';
  public devLogStatus: DeviceLogStatus = { capturing: false, totalLines: 0, droppedLines: 0, crashCount: 0 };
  public devAnalysis: DeviceLogAnalysis | null = null;
  public devDict: LogDictEntry[] = [];
  public devDictBusy = false;
  public devDictNewKw = '';
  public devDictNewTrans = '';
  public devDictNewCat = 'custom';
  public devDictNewMatch: 'substring' | 'regex' = 'substring';
  public devDictFilter = '';
  public devDictCategory = 'all';
  public devTransTestInput = '';
  public devTransTestOutput = '';
  public devPropFilter = '';
  public taskCheckpoints: TaskCheckpoint[] = [];
  public showProjectAudit = false;
  public lastRenderedViewKey = '';

  // Wave 2 State: Drag-and-Drop, F2FS, Cross-FS, Vendor_Boot, fstab, Remote Payload, sdat, SysModule, ADB App Audit
  public droppedAnalysis: DroppedFileAnalysis | null = null;
  public repackTargetFS: 'keep' | 'ext4' | 'erofs' = 'keep';
  public f2fsInspect: F2FSInfo | null = null;
  public bootStudioSubTab: 'boot' | 'vendor_boot' | 'fstab' = 'boot';
  public vendorBootInspect: VendorBootInfo | null = null;
  public vendorBootWorkDirs: VendorBootWorkDirSummary[] = [];
  public selectedVendorBootWorkDir = '';
  public vendorBootCmdline = '';
  public vendorBootClearCmdline = false;
  public vendorBootConfig = '';
  public vendorBootUseConfig = false;
  public vendorBootRamdiskFmt = 'keep';
  public vendorBootPadOriginal = true;
  public fstabRootDir = '';
  public fstabFiles: FstabFileInfo[] = [];
  public selectedFstabRelPath = '';
  public fstabDisableAVB = true;
  public fstabDisableEnc = false;
  public fstabConvertFs: 'none' | 'erofs_to_ext4' | 'ext4_to_erofs' = 'none';
  public fstabTargetMounts = '';
  public fstabLastPatch: FstabPatchResult | null = null;
  public payloadMode: 'local' | 'remote' = 'local';
  public payloadRemoteUrl = '';
  public payloadRemoteProbing = false;
  public payloadRemoteInspect: PayloadInspection | null = null;
  public payloadRemoteSelectedParts = new Set<string>();
  public sdatSourceMode: 'files' | 'zip' = 'files';
  public sdatTransferPath = '';
  public sdatDataPath = '';
  public sdatTransferInfo: TransferListInfo | null = null;
  public sdatZipPath = '';
  public sdatZipPartitions: string[] = [];
  public sdatZipPartition = '';
  public sdatZipSelectedParts = new Set<string>();
  public sdatBrotliPath = '';
  public imgToSdatInputPath = '';
  public imgToSdatPartition = '';
  public imgToSdatBrotli = false;
  public sysModWorkTree = '';
  public sysModDiff: WorkTreeDiffSummary | null = null;
  public sysModSelectedFiles = new Set<string>();
  public sysModSelectedProps = new Set<string>();
  public sysModCustomProps: PropOverride[] = [];
  public sysModNewPropKey = '';
  public sysModNewPropVal = '';
  public sysModReplaceText = '';
  public sysModId = 'omniforge_custom_mod';
  public sysModName = 'OmniForge 通用改包模块';
  public sysModVersion = 'v1.0.0';
  public sysModVersionCode = 1;
  public sysModAuthor = 'OmniForge';
  public sysModDesc = '由 OmniForge 生成的通用 Systemless 叠加模块';
  public adbPkgAuditLoading = false;
  public adbPkgAuditReport: DevicePackageAuditReport | null = null;
  public adbPkgSafetyFilter: 'recommended' | 'advanced' | 'expert' | 'unsafe' | 'all' = 'recommended';
  public adbPkgKeyword = '';
  public adbPkgSystemOnly = true;
  public adbPkgSelectedPaths = new Set<string>();
  public adbPkgModuleName = '';

  public imeComposing = false;
  private imeListenersBound = false;
  private globalErrorListenersBound = false;
  private pendingRenderAfterTyping = false;
  private pointerDownInApp = false;
  private storageRefreshTimer: number | null = null;

  public readonly mediaDarkQuery = window.matchMedia('(prefers-color-scheme: dark)');
  public readonly appLogViewer: ReusableLogViewer;
  public readonly deviceLogViewer: ReusableLogViewer;
  public readonly auditLogViewer: ReusableLogViewer;
  public propEditor = new PropEditor();

  constructor() {
    this.appLogViewer = new ReusableLogViewer({
      sourceLabel: '程序运行日志（含底层工具与运行态详情）',
      defaultExpandDetails: true,
      currentLogLevel: 'INFO',
      onOpenDir: async () => {
        const res = await Backend.openLogDirectory();
        if (!res.ok && res.error) this.showError(res.error);
      },
      onExport: async (filter) => {
        const res = await Backend.exportAppLogsDialog(filter);
        if (!res.ok && res.error) {
          this.showError(res.error);
          return;
        }
        if (res.data) {
          this.showNotice(`日志已导出至：${res.data}`);
        }
      },
      onExportBundle: async (filter) => {
        await flushUserActionsNow();
        const prev = await Backend.previewDiagnosticBundle(filter);
        if (!prev.ok || !prev.data) {
          if (prev.error) this.showError(prev.error);
          return;
        }
        this.diagExportFilter = filter;
        this.diagExportPreview = prev.data;
        this.diagExporting = false;
        this.render();
      },
      onFeedback: () => {
        void this.openFeedbackModal('bug', 'github');
      },
      onChangeLogLevel: async (level: LogLevel) => {
        const res = await Backend.setLogLevelQuick(level);
        if (!res.ok && res.error) {
          this.showError(res.error);
          return;
        }
        if (this.state) {
          this.state.settings.logging.level = level;
        }
        this.appLogViewer.setCurrentLogLevel(level);
        this.showNotice(`已实时切换日志采集级别为 ${level}`);
      },
    });
    this.deviceLogViewer = new ReusableLogViewer({
      sourceLabel: '设备 logcat 实时流 / 回放',
      enableTranslationToggle: true,
      defaultShowTranslation: true,
      onOpenDir: async () => {
        const res = await Backend.openDeviceLogDirectory();
        if (!res.ok && res.error) this.showError(res.error);
      },
      onExport: async (filter) => {
        const res = await Backend.exportFilteredDeviceLogsDialog(filter);
        if (!res.ok && res.error) {
          this.showError(res.error);
          return;
        }
        if (res.data?.outputPath) {
          const transHint = res.data.matchedLines > 0 ? `，含 ${res.data.matchedLines} 行中文释义` : '';
          this.showNotice(
            `设备日志已按当前筛选导出至：${res.data.outputPath}（共 ${res.data.totalLines} 行${transHint}）`,
          );
        }
      },
    });
    this.auditLogViewer = new ReusableLogViewer({
      sourceLabel: '工程操作留痕',
      onExport: async (filter) => {
        const res = await Backend.exportProjectAuditFilteredDialog(filter);
        if (!res.ok && res.error) {
          this.showError(res.error);
          return;
        }
        if (res.data) {
          this.showNotice(`工程操作留痕已按当前筛选导出至：${res.data}`);
        }
      },
    });
  }

  private isTextEntryElement(el: Element | null): boolean {
    if (!el) return false;
    if (el instanceof HTMLTextAreaElement) return true;
    if (el instanceof HTMLInputElement) {
      return !['button', 'submit', 'reset', 'checkbox', 'radio', 'file', 'range', 'color'].includes(el.type);
    }
    return false;
  }

  private flushPendingRenderIfIdle(): void {
    if (!this.pendingRenderAfterTyping || this.imeComposing || this.pointerDownInApp) return;
    if (this.isTextEntryElement(document.activeElement)) return;
    this.pendingRenderAfterTyping = false;
    if (!this.shouldPreserveEmbeddedViewer()) {
      this.render();
    }
  }

  private bindGlobalDiagnosticsAndIME(): void {
    if (!this.globalErrorListenersBound) {
      this.globalErrorListenersBound = true;
      window.addEventListener('error', (ev) => {
        const caller = ev.filename ? `${ev.filename.split('/').pop()}:${ev.lineno}:${ev.colno}` : 'window.error';
        const message = ev.message || '未捕获的前端运行时错误';
        const stack = ev.error instanceof Error ? ev.error.stack || ev.error.message : String(ev.error || '');
        void Backend.logFrontendDiagnostic('ERROR', 'frontend', caller, message, stack, 0);
      });
      window.addEventListener('unhandledrejection', (ev) => {
        const reason = ev.reason;
        const message = reason instanceof Error ? reason.message : String(reason || '未处理的 Promise Rejection');
        const stack = reason instanceof Error ? reason.stack || '' : '';
        void Backend.logFrontendDiagnostic('ERROR', 'frontend', 'unhandledrejection', message, stack, 0);
      });
      window.addEventListener(
        'mousedown',
        () => {
          this.pointerDownInApp = true;
        },
        true,
      );
      window.addEventListener(
        'mouseup',
        () => {
          this.pointerDownInApp = false;
          if (this.pendingRenderAfterTyping) {
            window.setTimeout(() => this.flushPendingRenderIfIdle(), 30);
          }
        },
        false,
      );
    }
    if (!this.imeListenersBound) {
      const appRoot = document.getElementById('app');
      if (appRoot) {
        this.imeListenersBound = true;
        appRoot.addEventListener(
          'compositionstart',
          () => {
            this.imeComposing = true;
          },
          true,
        );
        appRoot.addEventListener(
          'compositionend',
          (ev) => {
            this.imeComposing = false;
            const target = ev.target as HTMLElement | null;
            if (
              target instanceof HTMLInputElement &&
              (target.hasAttribute('data-browse-filter') ||
                target.hasAttribute('data-adb-pkg-kw') ||
                target.hasAttribute('data-debloat-filter') ||
                target.hasAttribute('data-compare-filter-kw') ||
                target.dataset.action === 'ide-tree-filter' ||
                target.dataset.portingRole === 'card-search' ||
                target.hasAttribute('data-porting-prop-search') ||
                target.hasAttribute('data-porting-feat-search'))
            ) {
              target.dispatchEvent(new Event('input', { bubbles: true }));
            }
            if (this.pendingRenderAfterTyping) {
              window.setTimeout(() => this.flushPendingRenderIfIdle(), 0);
            }
          },
          true,
        );
        appRoot.addEventListener('focusout', () => {
          if (this.pendingRenderAfterTyping && !this.pointerDownInApp) {
            window.setTimeout(() => this.flushPendingRenderIfIdle(), 0);
          }
        });
      }
    }
  }

  public scheduleWorkspaceStorageRefresh(delayMs = 1500): void {
    if (this.storageRefreshTimer !== null) {
      window.clearTimeout(this.storageRefreshTimer);
    }
    this.storageRefreshTimer = window.setTimeout(() => {
      this.storageRefreshTimer = null;
      void this.refreshWorkspaceStorage(false);
    }, delayMs);
  }

  private patchRunningTaskProgressInPlace(snap: TaskSnapshot): boolean {
    this.renderFooterOnly();
    const runningCount = (this.state?.tasks ?? []).filter(
      (t) => t.status === 'running' || t.status === 'queued',
    ).length;
    const pill = document.querySelector<HTMLElement>('.of-status-pill[data-action="goto-applogs"]');
    if (pill) {
      const dot = pill.querySelector<HTMLElement>('.of-status-dot');
      if (dot) dot.classList.toggle('busy', runningCount > 0);
      const labelSpan = pill.querySelectorAll('span')[1];
      if (labelSpan) labelSpan.textContent = runningCount > 0 ? `${runningCount} 运行中` : '就绪';
    }
    const progressBanners = document.querySelectorAll<HTMLElement>('.of-studio-progress');
    let patchedBanner = false;
    progressBanners.forEach((banner) => {
      const cancelBtn = Array.from(banner.querySelectorAll<HTMLButtonElement>('[data-cancel-task]')).find(
        (btn) => btn.dataset.cancelTask === snap.id,
      );
      if (!cancelBtn) return;
      const row = cancelBtn.parentElement?.parentElement?.parentElement;
      if (!row) return;
      const pctBadge = row.querySelector<HTMLElement>('.of-badge');
      if (pctBadge) pctBadge.textContent = `${snap.percent.toFixed(0)}%`;
      const stageSpan = cancelBtn.previousElementSibling as HTMLElement | null;
      if (stageSpan) stageSpan.textContent = formatTaskProgressMeta(snap);
      const fill = row.querySelector<HTMLElement>('.md3-progress-fill');
      if (fill) fill.style.width = `${Math.min(100, Math.max(0, snap.percent)).toFixed(1)}%`;
      patchedBanner = true;
    });
    if (snap.kind === 'app_update') {
      const dlStage = document.querySelector<HTMLElement>('[data-role="update-dl-stage"]');
      if (dlStage) {
        dlStage.textContent = `${snap.stageText} (${snap.percent.toFixed(0)}%)`;
        patchedBanner = true;
      }
      const dlBar = document.querySelector<HTMLElement>('[data-role="update-dl-bar"]');
      if (dlBar) {
        dlBar.style.width = `${Math.min(100, Math.max(0, snap.percent)).toFixed(1)}%`;
        patchedBanner = true;
      }
    }
    return patchedBanner;
  }

  private async hydrateSecondaryState(): Promise<void> {
    const listStartedVer = this.portingSync.beginListFetch();
    const [
      storageSettled,
      pluginsSettled,
      keysSettled,
      recipesSettled,
      bootDirsSettled,
      vendorBootDirsSettled,
      dictSettled,
      portingBoardsSettled,
      forceADBPresetsSettled,
      kbSettled,
    ] = await Promise.allSettled([
      Backend.listWorkspaceStorage(),
      Backend.listPlugins(),
      Backend.listAVBKeys(),
      Backend.listRecipes(),
      Backend.listBootWorkDirs(),
      Backend.listVendorBootWorkDirs(),
      Backend.getLogDictionary(),
      Backend.listPortingBoards(),
      Backend.listForceADBPresets(),
      Backend.searchKnowledgeBase(''),
    ]);
    if (kbSettled.status === 'fulfilled' && kbSettled.value.ok && kbSettled.value.data?.items) {
      this.kbCache = kbSettled.value.data.items;
    }
    await this.reloadDebloatPresets(false);
    await this.reloadExternalTools(false);

    let changed = false;
    if (
      portingBoardsSettled.status === 'fulfilled' &&
      portingBoardsSettled.value.ok &&
      portingBoardsSettled.value.data
    ) {
      this.portingSync.applyListResponse(listStartedVer, portingBoardsSettled.value.data, false);
      if (!this.portingActiveBoardId || !this.portingBoards.some((b) => b.id === this.portingActiveBoardId)) {
        this.portingActiveBoardId = this.portingBoards[0]?.id || '';
      }
      changed = true;
    }
    if (
      forceADBPresetsSettled.status === 'fulfilled' &&
      forceADBPresetsSettled.value.ok &&
      forceADBPresetsSettled.value.data
    ) {
      this.forceADBPresets = forceADBPresetsSettled.value.data;
      changed = true;
    }
    if (storageSettled.status === 'fulfilled' && storageSettled.value.ok && storageSettled.value.data) {
      this.workspaceStorage = storageSettled.value.data;
      changed = true;
    }
    if (keysSettled.status === 'fulfilled') {
      if (keysSettled.value.error) this.showError(keysSettled.value.error);
      this.storedAVBKeys = keysSettled.value.data ?? [];
      changed = true;
    }
    if (recipesSettled.status === 'fulfilled' && recipesSettled.value.ok && recipesSettled.value.data) {
      this.recipes = recipesSettled.value.data;
      if (!this.selectedRecipeId && recipesSettled.value.data[0]) {
        this.selectedRecipeId = recipesSettled.value.data[0].id;
      }
      changed = true;
    }
    if (bootDirsSettled.status === 'fulfilled' && bootDirsSettled.value.ok && bootDirsSettled.value.data) {
      this.bootWorkDirs = bootDirsSettled.value.data;
      if (!this.selectedBootWorkDir && bootDirsSettled.value.data[0]) {
        this.selectedBootWorkDir = bootDirsSettled.value.data[0].workDir;
        this.bootRepackCmdline = bootDirsSettled.value.data[0].meta.cmdline ?? '';
      }
      changed = true;
    }
    if (
      vendorBootDirsSettled.status === 'fulfilled' &&
      vendorBootDirsSettled.value.ok &&
      vendorBootDirsSettled.value.data
    ) {
      this.vendorBootWorkDirs = vendorBootDirsSettled.value.data;
      if (!this.selectedVendorBootWorkDir && vendorBootDirsSettled.value.data[0]) {
        this.selectedVendorBootWorkDir = vendorBootDirsSettled.value.data[0].workDir;
        this.vendorBootCmdline = vendorBootDirsSettled.value.data[0].cmdline ?? '';
        this.vendorBootConfig = vendorBootDirsSettled.value.data[0].bootconfig ?? '';
      }
      changed = true;
    }
    if (pluginsSettled.status === 'fulfilled' && pluginsSettled.value.ok && pluginsSettled.value.data) {
      this.pluginWorkspace = pluginsSettled.value.data;
      const firstReady = pluginsSettled.value.data.plugins.find((p) => p.status === 'ready');
      if (firstReady && !this.selectedPluginId) {
        this.selectedPluginId = firstReady.id;
        this.pluginTaskType = firstReady.manifest?.supported_tasks?.[0] || 'inspect';
      }
      changed = true;
    }
    if (dictSettled.status === 'fulfilled' && dictSettled.value.ok && dictSettled.value.data) {
      this.devDict = dictSettled.value.data;
      changed = true;
    }
    try {
      const logInit = await Backend.queryAppLogs({
        minLevel: 'DEBUG',
        tag: '',
        keyword: '',
        useRegex: false,
        afterId: 0,
        limit: 80,
      });
      if (logInit.ok && Array.isArray(logInit.data) && logInit.data.length > 0 && this.globalConsoleLogs.length === 0) {
        this.globalConsoleLogs = logInit.data.slice(-200);
        this.patchIdeConsoleBodyInPlace();
      }
    } catch {
      // Ignore initial console log hydration error
    }

    const activeTag = document.activeElement?.tagName;
    const isTyping = activeTag === 'INPUT' || activeTag === 'TEXTAREA';
    if (changed && !this.shouldPreserveEmbeddedViewer() && !this.imeComposing && !isTyping) {
      this.render();
    }
  }

  public async init(): Promise<void> {
    this.bindGlobalDiagnosticsAndIME();
    try {
      const savedLeft = window.localStorage.getItem('of_sidebar_collapsed');
      const savedRight = window.localStorage.getItem('of_ide_right_collapsed');
      const savedConsole = window.localStorage.getItem('of_ide_console_open');
      this.sidebarCollapsed = savedLeft !== null ? savedLeft === '1' : window.innerWidth < 1040;
      this.ideRightCollapsed = savedRight !== null ? savedRight === '1' : window.innerWidth < 1440;
      this.ideConsoleOpen = savedConsole !== null ? savedConsole === '1' : window.innerHeight >= 860;
      this.sdatBrotliPath = window.localStorage.getItem('of_sdat_brotli_path') || '';
      const lw = Number(window.localStorage.getItem('of_ide_left_width') || '252');
      const rw = Number(window.localStorage.getItem('of_ide_right_width') || '310');
      if (Number.isFinite(lw) && lw >= 190 && lw <= 460) this.ideLeftWidth = lw;
      if (Number.isFinite(rw) && rw >= 240 && rw <= 560) this.ideRightWidth = rw;
    } catch {
      // Ignore storage access restrictions
    }
    window.addEventListener('keydown', (ev) => {
      const mod = ev.ctrlKey || ev.metaKey;
      const key = ev.key.toLowerCase();
      if (mod && key === 'k') {
        ev.preventDefault();
        const inp = document.querySelector<HTMLInputElement>('[data-action="feature-search"]');
        if (inp) {
          inp.focus();
          inp.select();
        }
      } else if (mod && ev.altKey && key === 'b') {
        ev.preventDefault();
        this.ideRightCollapsed = !this.ideRightCollapsed;
        try {
          window.localStorage.setItem('of_ide_right_collapsed', this.ideRightCollapsed ? '1' : '0');
        } catch {
          // ignore
        }
        this.render();
      } else if (mod && !ev.altKey && !ev.shiftKey && key === 'b') {
        ev.preventDefault();
        this.sidebarCollapsed = !this.sidebarCollapsed;
        try {
          window.localStorage.setItem('of_sidebar_collapsed', this.sidebarCollapsed ? '1' : '0');
        } catch {
          // ignore
        }
        this.render();
      } else if (mod && !ev.altKey && key === 'j') {
        ev.preventDefault();
        this.ideConsoleOpen = !this.ideConsoleOpen;
        try {
          window.localStorage.setItem('of_ide_console_open', this.ideConsoleOpen ? '1' : '0');
        } catch {
          // ignore
        }
        this.render();
      } else if (ev.key === 'Escape') {
        if (this.pendingCmdConfirmModal) {
          this.pendingCmdConfirmModal = null;
          this.showNotice('已取消执行包含外部命令（run_command）的方案。');
          this.render();
        } else if (this.portingPresetsOpen) {
          this.portingPresetsOpen = false;
          this.render();
        } else if (this.feedbackDraft.open && !this.feedbackDraft.submitting) {
          this.closeFeedbackModal();
        } else if (this.onboardingState.open && !this.onboardingState.saving) {
          void this.completeOnboarding(true);
        } else if (this.newVersionPromptOpen) {
          this.newVersionPromptOpen = false;
          this.render();
        } else if (this.closePrompt) {
          this.closePrompt = null;
          this.closePromptRemember = false;
          this.render();
        } else if (this.showUpdateApplyConfirm && !this.updateApplying) {
          this.showUpdateApplyConfirm = false;
          this.render();
        } else if (this.diagExportPreview && !this.diagExporting) {
          this.diagExportPreview = null;
          this.diagExportFilter = null;
          this.render();
        } else if (this.showFactoryConfirm && !this.factoryResetting) {
          this.showFactoryConfirm = false;
          this.factoryConfirmText = '';
          this.render();
        } else if (this.showResetConfirm) {
          this.showResetConfirm = false;
          this.render();
        } else if (this.portingShareModalOpen) {
          this.portingShareModalOpen = false;
          this.render();
        } else if (this.portingAddPickerCol) {
          this.portingAddPickerCol = null;
          this.render();
        } else if (this.droppedAnalysis) {
          this.droppedAnalysis = null;
          this.render();
        } else if (this.featureSearchQuery) {
          this.closeQuickSearchInPlace();
        } else if (document.activeElement?.getAttribute('data-action') === 'feature-search') {
          (document.activeElement as HTMLElement).blur();
        }
      }
    });
    document.addEventListener('mousedown', (ev) => {
      if (!this.featureSearchQuery) return;
      const target = ev.target as HTMLElement | null;
      if (target?.closest('.of-quick-search-wrap')) return;
      this.closeQuickSearchInPlace();
    });

    this.mediaDarkQuery.addEventListener('change', async () => {
      try {
        if (this.state) {
          const refreshed = await Backend.refreshSystemTheme();
          if (refreshed.ok && refreshed.data) {
            this.state.systemTheme = refreshed.data;
          }
        }
        this.reapplyTheme();
        this.render();
      } catch {
        // Ignore transient theme refresh IPC errors
      }
    });

    try {
      // Phase 1 (critical fast paint): bootstrap + lightweight metadata -> render immediately
      const boot = await Backend.getBootstrapState();
      if (!boot.ok || !boot.data) {
        this.bannerError = boot.error || {
          code: 'OF-9001',
          userMessage: '读取初始化状态失败。',
        };
        this.render();
        return;
      }
      this.state = boot.data;
      if (boot.data.startupNotices && boot.data.startupNotices.length > 0) {
        this.startupNotice = boot.data.startupNotices.join(' ');
      }
      this.nameTemplateDraft = boot.data.settings.paths.outputNameTemplate;
      this.appLogViewer.setCurrentLogLevel(boot.data.settings.logging.level);
      this.reapplyTheme();

      const [initLogs, projects, workTreesResp, schemesResp, catalogResp, cpRes] = await Promise.all([
        Backend.queryAppLogs({
          minLevel: 'DEBUG',
          tag: '',
          keyword: '',
          useRegex: false,
          afterId: 0,
          limit: 2000,
        }),
        Backend.listFastbootProjects(),
        Backend.listPartitionWorkTrees(),
        Backend.listSchemes(),
        Backend.getSchemeCatalogMeta(),
        Backend.listTaskCheckpoints(),
        this.updateHashes(),
      ]);

      if (initLogs.ok && initLogs.data) {
        this.appLogViewer.setEntries(initLogs.data);
        this.portingLogs = initLogs.data.filter((e) => e.tag === 'porting' || e.message.includes('移植')).slice(-60);
      }
      if (projects.ok && projects.data) this.fastbootProjects = projects.data;
      if (workTreesResp.ok && workTreesResp.data) {
        this.partitionWorkTrees = workTreesResp.data;
        if (!this.studioWorkTree && workTreesResp.data[0]) {
          this.studioWorkTree = workTreesResp.data[0].workTree;
        }
      }
      if (catalogResp.ok && catalogResp.data) this.schemeCatalog = catalogResp.data;
      if (schemesResp.ok && schemesResp.data) {
        this.schemes = schemesResp.data;
        this.selectSchemeForEditor(this.state.activeSchemeId || schemesResp.data[0]?.id || '');
      }
      if (cpRes.ok && cpRes.data) {
        this.taskCheckpoints = cpRes.data;
      }

      // Subscribe to backend live events before first paint
      Backend.onFileDropped((analysis) => {
        // Do not hijack file drops when the Porting Share/Import modal is open for recipe dropzone imports.
        if (this.portingShareModalOpen) return;
        this.droppedAnalysis = analysis;
        this.droppedFileRecommendation = null;
        this.render();
        void Backend.recommendForDroppedPath(analysis.path).then((rec) => {
          if (rec.ok && rec.data && this.droppedAnalysis?.path === analysis.path) {
            this.droppedFileRecommendation = rec.data;
            this.render();
          }
        });
        void Backend.recordRecentFile(analysis.isDir ? 'directory' : 'file', analysis.path).then((rf) => {
          if (rf.ok && rf.data) this.recentFiles = rf.data;
        });
      });
      Backend.onAppLogBatch((batch) => {
        this.appLogViewer.appendBatch(batch);
        if (batch.length > 0) {
          this.globalConsoleLogs = [...this.globalConsoleLogs, ...batch].slice(-250);
          this.patchIdeConsoleBodyInPlace();
        }
        const portEntries = batch.filter((e) => e.tag === 'porting' || e.message.includes('移植'));
        if (portEntries.length > 0) {
          this.portingLogs = [...this.portingLogs, ...portEntries].slice(-60);
          if (
            this.activeZone === 'porting' &&
            this.portingLogDrawerOpen &&
            !this.isTextEntryElement(document.activeElement) &&
            !this.imeComposing
          ) {
            this.render();
          }
        }
      });
      Backend.onPortingUpdated((updatedBoard) => {
        this.portingSync.applyPushUpdate(updatedBoard);
        if (this.activeZone === 'porting') {
          if (!this.isTextEntryElement(document.activeElement) && !this.imeComposing) {
            this.render();
          } else {
            this.pendingRenderAfterTyping = true;
          }
        }
      });
      Backend.onDeviceLogBatch((batch) => {
        this.deviceLogViewer.appendBatch(batch);
      });
      Backend.onDeviceLogStatus((status) => {
        this.devLogStatus = status;
        const el = document.querySelector<HTMLElement>('[data-role="devlog-live-status"]');
        if (el) {
          el.textContent = `${status.capturing ? '抓取中' : '已停止'} · 已捕获 ${status.totalLines} 行 · 崩溃标记 ${status.crashCount} 条${status.droppedLines > 0 ? ` · ⚠ UI 丢行 ${status.droppedLines}` : ' · 零丢行'}`;
        }
        const errEl = document.querySelector<HTMLElement>('[data-role="devlog-live-error"]');
        if (errEl) {
          errEl.textContent = status.lastError ? ` · ${status.lastError}` : '';
        }
        const startBtn = document.querySelector<HTMLButtonElement>('[data-action="dev-start-capture"]');
        const stopBtn = document.querySelector<HTMLButtonElement>('[data-action="dev-stop-capture"]');
        if (startBtn) {
          startBtn.style.display = status.capturing ? 'none' : '';
          startBtn.disabled = !this.devSelectedSerial;
        }
        if (stopBtn) {
          stopBtn.style.display = status.capturing ? '' : 'none';
        }
        const hasLogs = status.totalLines > 0 || Boolean(status.sourceFile);
        for (const act of [
          'dev-analyze',
          'dev-extract-selinux',
          'dev-retranslate',
          'dev-export-raw',
          'dev-export-translated',
          'dev-export-help-bundle',
        ]) {
          const btn = document.querySelector<HTMLButtonElement>(`[data-action="${act}"]`);
          if (btn) btn.disabled = !hasLogs;
        }
      });

      Backend.onTaskUpdated((snap) => {
        if (!this.state) return;
        const idx = this.state.tasks.findIndex((t) => t.id === snap.id);
        const previousTaskStatus = idx >= 0 ? this.state.tasks[idx].status : null;
        if (idx >= 0) {
          this.state.tasks[idx] = snap;
        } else {
          this.state.tasks.unshift(snap);
        }

        // Surgical progress update: when already running and stays running, patch DOM in-place without destroying #app!
        if (previousTaskStatus === 'running' && snap.status === 'running') {
          this.patchRunningTaskProgressInPlace(snap);
          return;
        }

        if (snap.status === 'failed' && snap.error) {
          this.showError(snap.error);
        }
        if (snap.kind === 'app_update' && snap.status === 'succeeded' && snap.resultData) {
          this.stagedUpdate = snap.resultData as StagedUpdate;
          this.showNotice(
            `更新包 ${this.stagedUpdate.tag || `v${this.stagedUpdate.version}`} 已下载并通过 SHA-256 校验，点击「立即退出并安装」即可原地更新（保留 OmniForge_Data 与工程）。`,
          );
        }
        if (snap.kind === 'fastboot_import' && snap.status === 'succeeded') {
          const project = snap.resultData as FastbootProject;
          this.fastbootProjects = [project, ...this.fastbootProjects.filter((item) => item.id !== project.id)];
          this.fastbootProject = project;
          this.fastbootBaseline = null;
        }
        if (snap.kind === 'fastboot_project_audit' && snap.status === 'succeeded') {
          this.rememberFastbootBaseline(snap.resultData as FastbootProjectBaseline);
        }
        if (snap.kind === 'recipe_batch_replay' && snap.status === 'cancelled' && snap.resultData) {
          this.scheduleWorkspaceStorageRefresh();
        }
        if (snap.kind === 'smart_unpack' && snap.status === 'succeeded') {
          const sr = snap.resultData as SmartUnpackResult | undefined;
          const items = sr?.items ?? [];
          const preferredFs =
            items.find(
              (it) =>
                it.role === 'filesystem' &&
                it.status === 'unpacked' &&
                it.workDir &&
                (it.partitionName || '').toLowerCase().startsWith('system'),
            ) ?? items.find((it) => it.role === 'filesystem' && it.status === 'unpacked' && it.workDir);
          if (preferredFs?.workDir) {
            this.studioWorkTree = preferredFs.workDir;
            this.studioWorkTreeManual = false;
            this.studioManualFilesystem = '';
            this.studioManualPartition = '';
            this.repackOutName = '';
          }
          const bootItem = items.find((it) => it.role === 'boot' && it.status === 'unpacked' && it.workDir);
          if (bootItem?.workDir) {
            this.selectedBootWorkDir = bootItem.workDir;
            this.bootRepackClearCmdline = false;
            this.bootRepackRamdiskFmt = 'keep';
          }
          const vbootItem = items.find((it) => it.role === 'vendor_boot' && it.status === 'unpacked' && it.workDir);
          if (vbootItem?.workDir) {
            this.selectedVendorBootWorkDir = vbootItem.workDir;
            this.vendorBootClearCmdline = false;
            this.vendorBootUseConfig = false;
            this.vendorBootRamdiskFmt = 'keep';
          }
          void this.reloadPartitionWorkTrees(true);
          void this.reloadBootWorkDirs(false, false, true);
          void this.reloadVendorBootWorkDirs(false, false, true);
          this.scheduleWorkspaceStorageRefresh();
        }
        if (
          snap.status === 'succeeded' &&
          [
            'fastboot_import',
            'fastboot_repack',
            'fastboot_extract',
            'partition_unpack',
            'partition_unpack_batch',
            'smart_unpack',
            'sdat_zip_batch',
            'f2fs_extract',
            'ext4_repack',
            'erofs_repack',
            'super_extract',
            'super_extract_batch',
            'super_repack',
            'boot_unpack',
            'boot_repack',
            'vendor_boot_unpack',
            'vendor_boot_repack',
            'avb_sign',
            'avb_batch_sign',
            'composite_extract',
            'composite_extract_batch',
            'composite_replace',
            'debloat_module',
            'debloat_remove',
            'slim_repack',
            'sysmodule_build',
            'recipe_replay',
            'recipe_batch_replay',
            'plugin_task',
            'scheme_run',
            'scheme_batch',
            'root_inject',
            'semantic_gapps',
            'payload_extract',
            'payload_remote_extract',
            'payload_generate',
            'sdat_to_img',
            'img_to_sdat',
          ].includes(snap.kind)
        ) {
          this.scheduleWorkspaceStorageRefresh();
          if (snap.kind === 'partition_unpack') {
            const u = snap.resultData as { workTreeDir?: string } | undefined;
            if (u?.workTreeDir) {
              this.studioWorkTree = u.workTreeDir;
              this.studioWorkTreeManual = false;
              this.studioManualFilesystem = '';
              this.studioManualPartition = '';
              this.repackOutName = '';
            }
            void this.reloadPartitionWorkTrees(true);
          }
          if (snap.kind === 'partition_unpack_batch') {
            const b = snap.resultData as { items?: { workTreeDir?: string; status: string }[] } | undefined;
            const firstOk = b?.items?.find((it) => it.status === 'succeeded' && it.workTreeDir);
            if (firstOk?.workTreeDir) {
              this.studioWorkTree = firstOk.workTreeDir;
              this.studioWorkTreeManual = false;
              this.studioManualFilesystem = '';
              this.studioManualPartition = '';
              this.repackOutName = '';
            }
            void this.reloadPartitionWorkTrees(true);
          }
          if (snap.kind === 'boot_unpack') {
            const bu = snap.resultData as { workDir?: string; meta?: { cmdline?: string } } | undefined;
            if (bu?.workDir) {
              this.selectedBootWorkDir = bu.workDir;
              this.bootRepackCmdline = bu.meta?.cmdline ?? '';
              this.bootRepackClearCmdline = false;
              this.bootRepackRamdiskFmt = 'keep';
            }
            void this.reloadBootWorkDirs(true, false, true);
          }
          if (snap.kind === 'vendor_boot_unpack') {
            const vu = snap.resultData as
              { workDir?: string; info?: { cmdline?: string; bootconfig?: string } } | undefined;
            if (vu?.workDir) {
              this.selectedVendorBootWorkDir = vu.workDir;
              this.vendorBootCmdline = vu.info?.cmdline ?? '';
              this.vendorBootClearCmdline = false;
              this.vendorBootConfig = vu.info?.bootconfig ?? '';
              this.vendorBootUseConfig = false;
              this.vendorBootRamdiskFmt = 'keep';
            }
            void this.reloadVendorBootWorkDirs(true, false, true);
          }
        }
        if (
          (snap.kind === 'payload_extract' || snap.kind === 'scheme_run') &&
          ['succeeded', 'failed', 'cancelled'].includes(snap.status)
        ) {
          void this.reloadTaskCheckpoints(true);
        }
        if (snap.status === 'succeeded' && (snap.kind === 'debloat_remove' || snap.kind === 'slim_repack')) {
          this.debloatSelected.clear();
          this.debloatRemoveConfirmed = false;
          this.debloatDepsReport = null;
          if (this.debloatWorkTree) {
            void Backend.scanDebloatApps(this.debloatWorkTree).then((res) => {
              if (res.ok && res.data) {
                this.debloatScanId = res.data;
                this.render();
              }
            });
          }
        }
        // Refresh footer in-place when an embedded live log viewer is active or while typing in a text input/textarea.
        const isTyping = this.isTextEntryElement(document.activeElement);
        const isProgressTick = snap.status === 'running' || snap.status === 'queued';
        if (this.shouldPreserveEmbeddedViewer()) {
          this.patchRunningTaskProgressInPlace(snap);
          // Re-render when ADB package audit finishes building a module ZIP on device_log so the output card appears.
          if (this.activeZone === 'device_log' && snap.kind === 'sysmodule_build' && !isProgressTick) {
            this.render();
          }
        } else if (isTyping || this.imeComposing) {
          this.patchRunningTaskProgressInPlace(snap);
          if (!isProgressTick) {
            this.pendingRenderAfterTyping = true;
          }
        } else {
          if (
            snap.kind === 'avb_inspect' &&
            snap.status === 'succeeded' &&
            this.activeZone === 'projects' &&
            this.projectTab !== 'verify'
          ) {
            this.highlightedAnchor = '';
            this.projectTab = 'partitions';
            this.activeToolByTab.partitions = 'mod-unpack';
          }
          this.render();
          if (
            snap.kind === 'avb_inspect' &&
            snap.status === 'succeeded' &&
            this.activeZone === 'projects' &&
            this.projectTab === 'partitions'
          ) {
            document.getElementById('partition-avb-result')?.scrollIntoView({ block: 'nearest' });
          }
        }
      });

      Backend.onSettingsChanged((nextState) => {
        if (this.factoryResetting) return;
        const prevSavedTpl = this.state?.settings.paths.outputNameTemplate;
        this.state = nextState;
        this.appLogViewer.setCurrentLogLevel(nextState.settings.logging.level);
        if (prevSavedTpl !== nextState.settings.paths.outputNameTemplate) {
          this.nameTemplateDraft = nextState.settings.paths.outputNameTemplate;
        }
        this.reapplyTheme();
        if (!this.shouldPreserveEmbeddedViewer()) {
          if (this.isTextEntryElement(document.activeElement) || this.imeComposing) {
            this.pendingRenderAfterTyping = true;
          } else {
            this.render();
          }
        }
      });

      Backend.onCloseRequested((ev) => {
        if (this.portingSync.hasAnyDirty()) {
          void this.portingSync.saveAllDirtyBoards(true).then((ok) => {
            if (!ok) {
              this.showError({
                code: 'OF-SAVE',
                userMessage: '关闭前自动保存未落盘的移植看板失败，建议取消关闭并手动保存。',
              });
            }
          });
        }
        this.closePrompt = ev;
        this.closePromptRemember = false;
        this.render();
      });

      Backend.onTrayAction((action) => {
        if (action === 'check_updates') {
          this.jumpToFeatureById('updates');
          void this.checkForUpdates(false);
        }
      });

      // First paint IMMEDIATELY after Phase 1
      const appRootEl = document.getElementById('app');
      if (appRootEl) {
        installGlobalUserActionTracker(appRootEl);
      }
      // §1: Onboarding guide no longer auto-pops on first run; accessible manually via Help (?).
      this.render();

      // Phase 2 (non-blocking background hydration after first paint)
      void this.hydrateSecondaryState();
      void Backend.listSavedWirelessADB()
        .then((res) => {
          if (res.ok && res.data) this.savedWirelessADB = res.data;
        })
        .catch(() => {});
      void Backend.listRecentFiles()
        .then((res) => {
          if (res.ok && res.data) this.recentFiles = res.data;
        })
        .catch(() => {});
      void Backend.getStagedUpdate()
        .then((res) => {
          if (res.ok && res.data) {
            this.stagedUpdate = res.data;
            this.showSessionNoticeOnce(
              `staged-update:${res.data.version}`,
              `待安装更新已就绪：${res.data.tag || `v${res.data.version}`}（SHA-256 已校验），可在设置页安装。`,
            );
            if (this.activeZone === 'settings' && !this.isTextEntryElement(document.activeElement)) {
              this.render();
            }
          }
        })
        .catch(() => {});
      void this.reloadDataCleanup(false);
      this.schedulePeriodicUpdateCheck();
      if (this.state.settings.updates?.checkOnStartup !== false && !this.state.appVersion.startsWith('0.0.0-dev')) {
        void this.checkForUpdates(true);
      }
    } catch (err) {
      this.bannerError = {
        code: 'OF-9001',
        userMessage: err instanceof Error ? err.message : '初始化核心服务失败。',
      };
      this.render();
    }
  }

  public shouldPreserveEmbeddedViewer(): boolean {
    return (
      this.activeZone === 'app_logs' ||
      this.activeZone === 'device_log' ||
      (this.activeZone === 'projects' && this.projectTab === 'overview' && this.showProjectAudit)
    );
  }

  public async reloadDataCleanup(rerender = true): Promise<void> {
    try {
      const res = await Backend.inspectDataCleanup();
      if (res.ok && res.data) {
        this.dataCleanupSummary = res.data;
        if (rerender && !this.shouldPreserveEmbeddedViewer()) {
          const scrollEl = document.querySelector<HTMLElement>('[data-role="zone-body"]');
          const prevScrollTop = scrollEl?.scrollTop ?? 0;
          const anchor = this.activeZone === 'settings' ? this.highlightedAnchor : '';
          this.render();
          if (anchor) {
            requestAnimationFrame(() => {
              document.getElementById(anchor)?.scrollIntoView({ behavior: 'auto', block: 'start' });
            });
          } else if (prevScrollTop > 0) {
            const nextScrollEl = document.querySelector<HTMLElement>('[data-role="zone-body"]');
            if (nextScrollEl) nextScrollEl.scrollTop = prevScrollTop;
          }
        }
      }
    } catch {
      // Ignore transient IPC errors
    }
  }

  public showSessionNoticeOnce(key: string, msg: string): void {
    if (this.shownSessionNotices.has(key)) return;
    this.shownSessionNotices.add(key);
    this.showNotice(msg);
  }

  public schedulePeriodicUpdateCheck(): void {
    if (this.periodicUpdateTimer !== null) {
      window.clearInterval(this.periodicUpdateTimer);
      this.periodicUpdateTimer = null;
    }
    const cfg = this.state?.settings.updates;
    const hours = cfg?.periodicCheckHours ?? 6;
    if (!cfg || cfg.checkOnStartup === false || hours <= 0) return;
    if (this.state?.appVersion?.startsWith('0.0.0-dev')) return;
    const intervalMs = Math.max(1, hours) * 60 * 60 * 1000;
    this.periodicUpdateTimer = window.setInterval(() => {
      void this.checkForUpdates(true);
    }, intervalMs);
  }

  public async openFeedbackModal(
    kind: 'bug' | 'suggestion' = 'bug',
    targetGroup: 'github' | 'email' = 'github',
  ): Promise<void> {
    await flushUserActionsNow();
    recordUserAction(`打开反馈窗口（${kind === 'suggestion' ? '功能建议' : '问题反馈'}）`, 'feedback', targetGroup);
    this.feedbackDraft = {
      ...this.feedbackDraft,
      open: true,
      kind,
      targetGroup,
      channel: targetGroup === 'email' ? 'email_client' : 'github',
      errorMsg: '',
      result: null,
      loadingPreview: true,
    };
    this.render();
    try {
      const res = await Backend.previewFeedbackBundle();
      if (res.ok && res.data) {
        this.feedbackDraft.preview = res.data;
      } else if (res.error) {
        this.feedbackDraft.errorMsg = res.error.userMessage;
      }
    } catch (err) {
      this.feedbackDraft.errorMsg = err instanceof Error ? err.message : '读取日志统计失败。';
    } finally {
      this.feedbackDraft.loadingPreview = false;
      this.render();
    }
  }

  public closeFeedbackModal(): void {
    this.feedbackDraft.open = false;
    this.feedbackDraft.githubToken = '';
    this.feedbackDraft.smtpPassword = '';
    this.render();
  }

  public async submitFeedbackModal(): Promise<void> {
    const d = this.feedbackDraft;
    if (d.submitting) return;
    if (!d.title.trim()) {
      d.errorMsg = '请填写反馈标题。';
      this.render();
      return;
    }
    if (!d.description.trim()) {
      d.errorMsg = '请填写问题现象或功能建议详情。';
      this.render();
      return;
    }
    d.errorMsg = '';
    d.result = null;
    d.submitting = true;
    this.render();
    try {
      recordUserAction(`提交反馈（${d.kind} / ${d.channel}）`, 'feedback', `includeAllLogs=${d.includeAllLogs}`);
      await flushUserActionsNow();
      const res = await Backend.submitFeedback({
        kind: d.kind,
        channel: d.channel,
        title: d.title.trim(),
        description: d.description.trim(),
        stepsToReproduce: d.stepsToReproduce.trim(),
        contact: d.contact.trim(),
        includeAllLogs: d.includeAllLogs,
        uploadGist: d.channel === 'github_api' ? d.uploadGist : false,
        githubToken: d.channel === 'github_api' ? d.githubToken.trim() : undefined,
        smtpConfig:
          d.channel === 'email_smtp'
            ? {
                host: d.smtpHost.trim(),
                port: Number(d.smtpPort) || (d.smtpUseTls ? 465 : 587),
                username: d.smtpUsername.trim(),
                password: d.smtpPassword,
                fromAddress: d.smtpFrom.trim() || undefined,
                useTls: d.smtpUseTls,
              }
            : undefined,
      });
      if (!res.ok || !res.data) {
        d.errorMsg = res.error?.userMessage || '提交反馈失败。';
        return;
      }
      d.result = res.data;
      // Clear ephemeral credentials immediately after successful dispatch (BUG-017).
      d.githubToken = '';
      d.smtpPassword = '';
      if (res.data.clipboardText && typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        void navigator.clipboard.writeText(res.data.clipboardText).catch(() => {});
      }
      this.showNotice(res.data.summary);
    } catch (err) {
      d.errorMsg = err instanceof Error ? err.message : '提交反馈时发生异常。';
    } finally {
      d.submitting = false;
      this.render();
    }
  }

  public openOnboardingModal(stepIndex = 0): void {
    recordUserAction('打开新手引导与功能详解', 'onboarding', `step=${stepIndex + 1}`);
    this.onboardingState = {
      open: true,
      stepIndex: Math.max(0, Math.min(ONBOARDING_STEPS.length - 1, stepIndex)),
      checkOnStartup: this.state?.settings.updates?.checkOnStartup !== false,
      autoPromptOnNewVersion: this.state?.settings.updates?.autoPromptOnNewVersion !== false,
      saving: false,
    };
    this.render();
  }

  public async completeOnboarding(skipped: boolean): Promise<void> {
    if (this.onboardingState.saving) return;
    this.onboardingState.saving = true;
    this.render();
    const checkOnStartup = this.onboardingState.checkOnStartup;
    const autoPrompt = this.onboardingState.autoPromptOnNewVersion;
    const appVer = this.state?.appVersion || '0.0.0-dev';
    try {
      recordUserAction(skipped ? '跳过首次使用引导' : '完成首次使用引导', 'onboarding', `version=${appVer}`);
      await this.saveSettings((d) => {
        d.onboarding = { completed: true, completedVersion: appVer };
        if (!skipped) {
          d.updates = {
            ...(d.updates ?? { checkOnStartup: true }),
            checkOnStartup,
            autoPromptOnNewVersion: autoPrompt,
          };
        }
      });
      this.schedulePeriodicUpdateCheck();
    } finally {
      this.onboardingState.saving = false;
      this.onboardingState.open = false;
      if (this.pendingUpdatePrompt && this.updateCheck?.updateAvailable) {
        this.pendingUpdatePrompt = false;
        this.newVersionPromptOpen = true;
      }
      this.render();
    }
  }

  public async checkForUpdates(silent = false): Promise<void> {
    if (this.updateChecking) return;
    this.updateChecking = true;
    if (!silent) {
      this.render();
    }
    try {
      const res = await Backend.checkForUpdates();
      if (!res.ok) {
        if (!silent && res.error) {
          this.showError(res.error);
        }
        return;
      }
      this.updateCheck = res.data;
      const updatesCfg = this.state?.settings.updates;
      const skippedVer = (updatesCfg?.skippedVersion || '').trim();
      const shouldPrompt =
        res.data.updateAvailable &&
        (!silent || (updatesCfg?.autoPromptOnNewVersion !== false && skippedVer !== res.data.latestVersion));

      if (shouldPrompt) {
        if (this.onboardingState.open) {
          this.pendingUpdatePrompt = true;
        } else {
          this.newVersionPromptOpen = true;
        }
      }

      if (!silent) {
        if (res.data.skipped && res.data.isDevBuild) {
          this.showNotice(
            `当前为开发构建 (v${res.data.currentVersion})，已跳过自动更新检查；可点击「GitHub Releases」查看正式版。`,
          );
        } else if (res.data.updateAvailable) {
          this.showNotice(`发现新版本 ${res.data.latestTag}，可在弹窗或设置页一键下载校验并原地安全更新。`);
        } else if (res.data.isDevBuild) {
          this.showNotice(`当前为开发构建，GitHub 最新正式版为 ${res.data.latestTag}。`);
        } else {
          this.showNotice(`当前已是最新版本 (v${res.data.currentVersion})。`);
        }
      }
    } catch (err) {
      if (!silent) {
        this.showError({
          code: 'OF-9001',
          userMessage: err instanceof Error ? err.message : '检查更新失败。',
        });
      }
    } finally {
      this.updateChecking = false;
      const isTyping = this.isTextEntryElement(document.activeElement);
      if (this.newVersionPromptOpen || (!this.shouldPreserveEmbeddedViewer() && !this.imeComposing && !isTyping)) {
        this.render();
      }
    }
  }

  public async downloadStagedUpdate(): Promise<void> {
    const chk = this.updateCheck;
    if (!chk || !chk.assetName || !chk.assetDownloadUrl || !chk.checksumsUrl) {
      this.showError({
        code: 'OF-1002',
        userMessage: '当前 Release 缺少完整的更新包或 SHA256SUMS.txt，请前往 Release 页面手动下载。',
      });
      return;
    }
    this.stagedUpdate = null;
    const res = await Backend.downloadUpdate({
      version: chk.latestVersion,
      tag: chk.latestTag,
      assetName: chk.assetName,
      assetDownloadUrl: chk.assetDownloadUrl,
      checksumsUrl: chk.checksumsUrl,
      expectedSize: chk.assetSizeBytes,
    });
    if (!res.ok && res.error) {
      this.showError(res.error);
      return;
    }
    this.showNotice(`已开始下载并校验 ${chk.latestTag}，可在底部任务栏查看实时进度。`);
    this.render();
  }

  public async reloadTaskCheckpoints(rerender = true): Promise<void> {
    const res = await Backend.listTaskCheckpoints();
    if (res.ok && res.data) {
      this.taskCheckpoints = res.data;
      if (rerender && !this.shouldPreserveEmbeddedViewer()) {
        this.render();
      }
    }
  }

  public reapplyTheme(): void {
    if (!this.state) return;
    this.monet = computeMonetTheme(this.state.settings.appearance, this.state.systemTheme, this.mediaDarkQuery.matches);
    applyMonetThemeToDocument(this.monet);
  }

  private clearBannerNoticeTimer(): void {
    if (this.bannerNoticeTimer !== null) {
      window.clearTimeout(this.bannerNoticeTimer);
      this.bannerNoticeTimer = null;
    }
    if (this.bannerNoticeLeaveTimer !== null) {
      window.clearTimeout(this.bannerNoticeLeaveTimer);
      this.bannerNoticeLeaveTimer = null;
    }
  }

  private scheduleBannerNoticeAutoDismiss(delayMs = 4800): void {
    this.clearBannerNoticeTimer();
    if (!this.bannerNotice || this.bannerError) return;
    const seq = ++this.bannerNoticeSeq;
    this.bannerNoticeTimer = window.setTimeout(() => {
      this.bannerNoticeTimer = null;
      if (seq !== this.bannerNoticeSeq || !this.bannerNotice || this.bannerError) return;
      const toast = document.querySelector<HTMLElement>(
        '[data-role="alerts-host"] .of-alert-info:not([role="status"])',
      );
      if (toast) {
        toast.classList.add('of-toast-leaving');
        this.bannerNoticeLeaveTimer = window.setTimeout(() => {
          this.bannerNoticeLeaveTimer = null;
          if (seq !== this.bannerNoticeSeq) return;
          this.bannerNotice = null;
          this.renderAlertsOnly();
        }, 180);
      } else {
        this.bannerNotice = null;
        this.renderAlertsOnly();
      }
    }, delayMs);
  }

  public showError(err: PublicError): void {
    this.clearBannerNoticeTimer();
    this.bannerError = err;
    this.bannerNotice = null;
    this.alertAnimatePending = true;
    if (this.shouldPreserveEmbeddedViewer()) {
      this.renderAlertsOnly();
    } else {
      this.render();
    }
  }

  public showNotice(msg: string): void {
    this.bannerNotice = msg;
    this.bannerError = null;
    this.alertAnimatePending = true;
    this.scheduleBannerNoticeAutoDismiss(4800);
    if (this.shouldPreserveEmbeddedViewer()) {
      this.renderAlertsOnly();
    } else {
      this.render();
    }
  }

  public renderAlertsWithJumpHtml(): string {
    const animate = this.alertAnimatePending;
    this.alertAnimatePending = false;
    let base = renderAlertsHtml(this.bannerError, this.bannerNotice, this.startupNotice);
    if (this.bannerError) {
      base = base.replace(
        '<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dismiss-alert">关闭</button>',
        `<div class="of-super-controls" style="flex-shrink:0;">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="jump-error-log">定位底层日志</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="dismiss-alert">关闭</button>
        </div>`,
      );
    }
    if (animate && base) {
      base = base
        .replace('class="of-alert-error"', 'class="of-alert-error of-toast-enter"')
        .replace(/class="of-alert-info"(?! role="status")/, 'class="of-alert-info of-toast-enter"');
    }
    return base;
  }

  private bindAlertToastHost(host: HTMLElement): void {
    host.onmouseenter = () => {
      this.clearBannerNoticeTimer();
    };
    host.onmouseleave = () => {
      if (this.bannerNotice && !this.bannerError) {
        this.scheduleBannerNoticeAutoDismiss(2400);
      }
    };
    host.querySelector('[data-action="jump-error-log"]')?.addEventListener('click', () => {
      this.jumpToErrorLog(this.bannerError?.code);
    });
    host.querySelector('[data-action="dismiss-startup-notice"]')?.addEventListener('click', () => {
      this.startupNotice = null;
      this.renderAlertsOnly();
    });
    host.querySelector('[data-action="dismiss-alert"]')?.addEventListener('click', () => {
      this.clearBannerNoticeTimer();
      this.bannerError = null;
      this.bannerNotice = null;
      this.renderAlertsOnly();
    });
  }

  public jumpToErrorLog(errorCode?: string): void {
    const code = (errorCode || this.bannerError?.code || '').trim();
    void (async () => {
      if (!(await this.switchZone('app_logs'))) return;
      this.appLogViewer.focusErrorFilter(code);
      const res = await Backend.queryAppLogs({
        minLevel: 'DEBUG',
        tag: '',
        keyword: '',
        useRegex: false,
        afterId: 0,
        limit: 2000,
      });
      if (res.ok && res.data) {
        this.appLogViewer.setEntries(res.data);
        this.appLogViewer.focusErrorFilter(code);
      }
    })();
  }

  public renderAlertsOnly(): void {
    const host = document.querySelector<HTMLElement>('[data-role="alerts-host"]');
    if (!host) return;
    host.innerHTML = this.renderAlertsWithJumpHtml();
    this.bindAlertToastHost(host);
  }

  public async switchZone(zone: NavZone): Promise<boolean> {
    if (this.activeZone === 'porting' && zone !== 'porting') {
      if (!(await this.ensureActivePortingBoardSaved('离开移植看板'))) {
        return false;
      }
    }
    if (this.activeZone === 'app_logs' && zone !== 'app_logs') {
      this.appLogViewer.unmount();
    }
    if (this.activeZone === 'device_log' && zone !== 'device_log') {
      this.deviceLogViewer.unmount();
    }
    if (this.activeZone === 'projects' && zone !== 'projects') {
      this.auditLogViewer.unmount();
    }
    this.featureSearchQuery = '';
    this.featureSearchActiveIdx = 0;
    const prevZone = this.activeZone;
    this.activeZone = zone;
    if (prevZone !== zone) {
      recordUserAction(`切换工作区：${zone}`, 'nav:zone', `from=${prevZone} to=${zone}`);
    }
    this.render();
    if (zone === 'settings') {
      void this.reloadDataCleanup(true);
    }
    if (zone === 'porting') {
      void this.ensurePortingLoaded();
    }
    return true;
  }

  public getActivePortingBoard(): PortingBoard | null {
    if (!this.portingBoards.length) return null;
    const found = this.portingBoards.find((b) => b.id === this.portingActiveBoardId);
    if (found) return found;
    this.portingActiveBoardId = this.portingBoards[0].id;
    return this.portingBoards[0];
  }

  public async ensurePortingLoaded(force = false): Promise<void> {
    const listStartedVer = this.portingSync.beginListFetch();
    try {
      const [catRes, boardsRes] = await Promise.all([
        this.portingCatalog.length && !force ? Promise.resolve(null) : Backend.getPortingCatalog(),
        Backend.listPortingBoards(),
      ]);
      if (catRes && catRes.ok && catRes.data) {
        this.portingCatalog = catRes.data;
      }
      if (boardsRes.ok && boardsRes.data) {
        this.portingSync.applyListResponse(listStartedVer, boardsRes.data, force);
        if (!this.portingActiveBoardId || !this.portingBoards.some((b) => b.id === this.portingActiveBoardId)) {
          this.portingActiveBoardId = this.portingBoards[0]?.id || '';
        }
      }
      if (this.activeZone === 'porting') {
        if (this.isTextEntryElement(document.activeElement) || this.imeComposing) {
          this.pendingRenderAfterTyping = true;
        } else {
          this.render();
        }
      }
    } catch {
      // Ignore transient IPC errors
    }
  }

  public async ensureActivePortingBoardSaved(actionLabel: string): Promise<boolean> {
    const active = this.getActivePortingBoard();
    if (!active) return true;
    if (!this.portingSync.isBoardBusyOrDirty(active.id)) return true;
    const ok = await this.saveActivePortingBoard(false, true);
    if (!ok) {
      this.showError({
        code: 'OF-SAVE',
        userMessage: `保存当前看板「${active.name}」失败，已阻止${actionLabel}以防未保存改动丢失。`,
      });
      return false;
    }
    return true;
  }

  public async selectPortingBoard(targetBoardId: string, targetCardId = ''): Promise<boolean> {
    if (!targetBoardId) return false;
    if (targetBoardId === this.portingActiveBoardId) {
      if (targetCardId) {
        this.portingSelectedCardId = targetCardId;
        this.render();
      }
      return true;
    }
    if (!(await this.ensureActivePortingBoardSaved('切换看板'))) {
      return false;
    }
    this.portingActiveBoardId = targetBoardId;
    this.portingSelectedCardId = targetCardId;
    this.portingAddPickerCol = null;
    this.portingConfirmDeleteId = '';
    this.portingUndoStack = [];
    this.portingRedoStack = [];
    this.portingSnapshots = [];
    this.portingSnapshotBarOpen = false;
    this.portingELFReport = null;
    this.portingLastExport = null;
    this.portingImportPreview = null;
    this.portingImportPreviewRawText = '';
    this.portingPropLimit = 100;
    this.portingFeatureLimit = 100;
    this.resetPortingBoardProState();
    this.render();
    return true;
  }

  public resetSELinuxEnforcingState(): void {
    this.seEnfCandidates = [];
    this.seEnfSelectedIds.clear();
    this.seEnfActionOverrides = {};
    this.seEnfPatchPlan = null;
    this.seEnfSession = null;
    this.seEnfSwitchDiff = null;
  }

  public resetPortingBoardProState(): void {
    this.compatPreflightReport = null;
    this.compatPreflightDonor = '';
    this.compatPreflightBase = '';
    this.vintfAlignReport = null;
    this.vintfSelections = {};
    this.vintfPatchPlan = null;
    this.vintfDonorRoot = '';
    this.vintfBaseRoot = '';
    this.releaseNotesDraft = null;
    this.releaseNotesBundle = null;
  }

  public async createBlankPortingBoard(): Promise<void> {
    await this.createPortingBoardFromTemplate('blank');
  }

  public async createPortingBoardFromTemplate(templateType: PortingType): Promise<void> {
    await this.busyOps.run('porting:create-board', async () => {
      if (!(await this.ensureActivePortingBoardSaved('新建看板'))) {
        return;
      }
      this.render();
      const res = await Backend.createPortingBoardFromTemplate(templateType, '');
      if (!res.ok || !res.data) {
        if (res.error) this.showError(res.error);
        this.render();
        return;
      }
      this.portingBoards = [res.data, ...this.portingBoards.filter((b) => b.id !== res.data.id)];
      this.portingSync.markSynced(res.data.id);
      this.portingActiveBoardId = res.data.id;
      this.portingSelectedCardId = '';
      this.portingAddPickerCol = null;
      this.portingTemplatePickerOpen = false;
      this.portingConfirmDeleteId = '';
      this.portingUndoStack = [];
      this.portingRedoStack = [];
      this.portingLastExport = null;
      this.portingImportPreview = null;
      this.portingImportPreviewRawText = '';
      this.portingPropLimit = 100;
      this.portingFeatureLimit = 100;
      this.resetPortingBoardProState();
      this.render();
    });
  }

  public mutateActivePortingBoard(mutator: (board: PortingBoard) => void, recordUndo = true): void {
    const active = this.getActivePortingBoard();
    if (!active) return;
    const before = recordUndo ? structuredClone(active) : null;
    mutator(active);
    if (before) {
      this.portingUndoStack.push({ before, after: structuredClone(active) });
      if (this.portingUndoStack.length > 40) this.portingUndoStack.shift();
      this.portingRedoStack = [];
    }
    this.markPortingBoardDirty(active.id);
    this.portingConfirmDeleteId = '';
    this.render();
    this.schedulePortingAutoSave();
  }

  public insertPortingCardsBatch(cards: Omit<PortingCard, 'id'>[]): void {
    if (!cards.length) return;
    this.mutateActivePortingBoard((b) => {
      cards.forEach((tpl, idx) => {
        const id = `card-${Date.now().toString(36)}-${idx}-${Math.random().toString(36).slice(2, 6)}`;
        b.cards.push({
          ...tpl,
          id,
          config: JSON.parse(JSON.stringify(tpl.config ?? {})) as Record<string, unknown>,
        });
      });
    });
  }

  public getPortingRecentLogs(): LogEntry[] {
    return this.portingLogs.slice(-30).reverse();
  }

  public addPortingCard(cardType: string, col: PortingColumnId): void {
    const entry = this.portingCatalog.find((e) => e.type === cardType);
    const id = `card-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 6)}`;
    const initialConfig: Record<string, unknown> =
      cardType === 'modify_force_adb' ? { presetId: 'coloros_15_16', exportAsModule: true } : {};
    const card: PortingCard = {
      id,
      type: cardType,
      column: col,
      title: entry?.title || cardType,
      status: 'unconfigured',
      enabled: true,
      config: initialConfig,
    };
    this.portingAddPickerCol = null;
    this.portingSelectedCardId = id;
    this.ideRightCollapsed = false;
    try {
      window.localStorage.setItem('of_ide_right_collapsed', '0');
    } catch {
      // ignore
    }
    this.mutateActivePortingBoard((b) => {
      b.cards.push(card);
    });
  }

  public movePortingCard(
    sourceCardId: string,
    targetCol: PortingColumnId,
    targetCardId: string | null,
    insertBefore: boolean,
  ): void {
    const active = this.getActivePortingBoard();
    if (!active) return;
    const src = active.cards.find((c) => c.id === sourceCardId);
    if (!src || src.status === 'running') return;
    this.mutateActivePortingBoard((b) => {
      const idx = b.cards.findIndex((c) => c.id === sourceCardId);
      if (idx < 0) return;
      const [moved] = b.cards.splice(idx, 1);
      moved.column = targetCol;
      if (targetCardId) {
        const targetIdx = b.cards.findIndex((c) => c.id === targetCardId);
        if (targetIdx >= 0) {
          b.cards.splice(insertBefore ? targetIdx : targetIdx + 1, 0, moved);
          return;
        }
      }
      b.cards.push(moved);
    });
  }

  public undoPortingBoard(): void {
    const active = this.getActivePortingBoard();
    if (!active || this.portingUndoStack.length === 0) return;
    const step = this.portingUndoStack.at(-1)!;
    const prev = this.portingSync.applyHistory(active, step.after, step.before);
    if (!prev) return;
    this.portingUndoStack.pop();
    this.portingRedoStack.push(step);
    const idx = this.portingBoards.findIndex((b) => b.id === active.id);
    if (idx >= 0) this.portingBoards[idx] = prev;
    if (this.portingSelectedCardId && !prev.cards.some((c) => c.id === this.portingSelectedCardId)) {
      this.portingSelectedCardId = '';
    }
    this.markPortingBoardDirty(active.id);
    this.render();
    this.schedulePortingAutoSave();
  }

  public redoPortingBoard(): void {
    const active = this.getActivePortingBoard();
    if (!active || this.portingRedoStack.length === 0) return;
    const step = this.portingRedoStack.at(-1)!;
    const next = this.portingSync.applyHistory(active, step.before, step.after);
    if (!next) return;
    this.portingRedoStack.pop();
    this.portingUndoStack.push(step);
    const idx = this.portingBoards.findIndex((b) => b.id === active.id);
    if (idx >= 0) this.portingBoards[idx] = next;
    this.markPortingBoardDirty(active.id);
    this.render();
    this.schedulePortingAutoSave();
  }

  public schedulePortingAutoSave(boardId?: string): void {
    const targetId = boardId || this.portingActiveBoardId;
    if (!targetId) return;
    const prev = this.portingAutoSaveTimers.get(targetId);
    if (prev !== undefined) {
      window.clearTimeout(prev);
    }
    const timer = window.setTimeout(() => {
      this.portingAutoSaveTimers.delete(targetId);
      void this.portingSync.saveBoard(targetId, false);
    }, 450);
    this.portingAutoSaveTimers.set(targetId, timer);
  }

  public async flushBeforeExit(actionLabel: string): Promise<boolean> {
    if (this.portingSync.hasAnyDirty() || this.portingSync.isSaving) {
      const ok = await this.portingSync.saveAllDirtyBoards(true);
      if (!ok) {
        const proceed = window.confirm(
          `部分移植看板未保存内容落盘失败。确定仍要继续「${actionLabel}」并放弃未保存改动吗？`,
        );
        if (!proceed) return false;
      }
    }
    if (this.isSchemeDraftDirty()) {
      const proceed = window.confirm(`自动化方案编辑器仍有未保存的草稿改动，确定要继续「${actionLabel}」并放弃吗？`);
      if (!proceed) return false;
    }
    return true;
  }

  public async saveActivePortingBoard(notify = false, waitUntilClean = false): Promise<boolean> {
    const active = this.getActivePortingBoard();
    if (!active) return false;
    return this.portingSync.saveBoard(active.id, notify, waitUntilClean);
  }

  public async deleteActivePortingBoard(): Promise<void> {
    await this.busyOps.run('porting:delete-board', async () => {
      const active = this.getActivePortingBoard();
      if (!active) return;
      this.render();
      try {
        if (!(await this.ensureActivePortingBoardSaved('删除看板'))) {
          return;
        }
        const current = this.getActivePortingBoard();
        if (!current || current.id !== active.id || this.portingSync.isBoardBusyOrDirty(active.id)) return;
        const res = await Backend.deletePortingBoard(current.id, current.revision ?? 0, current.generation ?? '');
        if (!res.ok) {
          if (res.error) this.showError(res.error);
          return;
        }
        this.portingSync.markDeleted(active.id);
        this.portingBoards = this.portingBoards.filter((b) => b.id !== active.id);
        this.portingActiveBoardId = this.portingBoards[0]?.id || '';
        this.portingSelectedCardId = '';
        this.portingAddPickerCol = null;
        this.portingConfirmDeleteId = '';
        this.portingUndoStack = [];
        this.portingRedoStack = [];
        this.showNotice(`已删除移植看板「${active.name}」。`);
      } finally {
        this.render();
      }
    });
  }

  public saveSettings(mutator: (draft: GlobalSettings) => void): Promise<boolean> {
    let succeeded = false;
    const run = async (): Promise<void> => {
      if (!this.state) return;
      const draft: GlobalSettings = JSON.parse(JSON.stringify(this.state.settings));
      mutator(draft);
      const res = await Backend.updateSettings(draft);
      if (!res.ok || !res.data) {
        if (res.error) this.showError(res.error);
        return;
      }
      const prevSavedTpl = this.state.settings.paths.outputNameTemplate;
      this.state = res.data;
      if (prevSavedTpl !== res.data.settings.paths.outputNameTemplate) {
        this.nameTemplateDraft = res.data.settings.paths.outputNameTemplate;
      }
      this.bannerError = null;
      succeeded = true;
      this.reapplyTheme();
      this.render();
    };
    const next = this.settingsSaveChain.then(run, run);
    this.settingsSaveChain = next.catch(() => {});
    return next.then(() => succeeded);
  }

  public renderFooterOnly(): void {
    const footerEl = document.querySelector<HTMLElement>('[data-role="task-footer"]');
    if (footerEl && this.state) {
      footerEl.innerHTML = buildFooterInnerHtml(
        this.state.tasks,
        this.state.appVersion || '',
        this.state.goVersion || '',
      );
      this.bindFooterEvents(footerEl);
    }
  }

  public getActiveTool(tab: Exclude<ProjectSubTab, 'overview'>): string {
    const tools = SECTION_TOOLS[tab];
    const current = this.activeToolByTab[tab];
    if (tools.some((t) => t.id === current)) return current;
    return tools[0].id;
  }

  private syncActiveToolFromAnchor(): void {
    if (this.activeZone !== 'projects' || this.projectTab === 'overview' || !this.highlightedAnchor) return;
    const tools = SECTION_TOOLS[this.projectTab];
    if (tools.some((t) => t.id === this.highlightedAnchor)) {
      this.activeToolByTab[this.projectTab] = this.highlightedAnchor;
    }
  }

  public getGlobalConsoleLogs(): LogEntry[] {
    return this.globalConsoleLogs;
  }

  public clearGlobalConsoleView(): void {
    this.globalConsoleLogs = [];
    this.patchIdeConsoleBodyInPlace();
  }

  private patchIdeConsoleBodyInPlace(): void {
    if (!this.ideConsoleOpen) return;
    const body = document.querySelector<HTMLElement>('[data-role="ide-console-body"]');
    if (!body) return;
    const lvlFilter = this.ideConsoleLevel || 'ALL';
    const filtered =
      lvlFilter === 'ALL'
        ? this.globalConsoleLogs
        : this.globalConsoleLogs.filter((e) => (e.level || '').toUpperCase() === lvlFilter);
    const shown = filtered.slice(-80);
    body.innerHTML =
      shown.length === 0
        ? `<div class="of-ide-console-empty">暂无匹配的全局运行日志（启动任务或执行操作后实时输出）。</div>`
        : shown
            .map((e) => {
              const ts = (e.timestamp || '').slice(11, 19) || e.timestamp || '';
              const lvl = (e.level || 'INFO').toUpperCase();
              return `<div class="of-ide-console-line is-${lvl.toLowerCase()}"><span class="of-ide-cl-ts">[${esc(ts)}]</span><span class="of-ide-cl-lvl">[${esc(lvl)}]</span><span class="of-ide-cl-tag">[${esc(e.tag || 'app')}]</span><span class="of-ide-cl-msg">${esc(e.message)}</span></div>`;
            })
            .join('');
    body.scrollTop = body.scrollHeight;
  }

  public renderSidebarEmptyActionsHtml(): string {
    return `<div style="display:flex; flex-direction:column; gap:5px;">
      <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" style="width:100%; min-height:28px; height:auto; font-size:11.5px; padding:4px 8px;" data-sidebar-project-tab="packages">打开整包 / OTA</button>
      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" style="width:100%; min-height:28px; height:auto; font-size:11.5px; padding:4px 8px;" data-sidebar-project-tab="partitions">解包单镜像</button>
    </div>`;
  }

  public setActiveEditWorkTree(val: string): void {
    if (!val) return;
    if (this.studioWorkTree !== val) {
      this.repackOutName = '';
    }
    this.studioWorkTree = val;
    this.studioWorkTreeManual = false;
    this.studioManualFilesystem = '';
    this.studioManualPartition = '';
    this.propForceSwitch = true;
    if (this.debloatWorkTree !== val) {
      this.debloatWorkTree = val;
      this.debloatScanId = '';
      this.debloatSelected.clear();
      this.debloatRemoveConfirmed = false;
      this.debloatLastChecklist = null;
    }
    if (this.sysModWorkTree !== val) {
      this.sysModWorkTree = val;
      this.sysModDiff = null;
      this.sysModSelectedFiles?.clear();
      this.sysModSelectedProps?.clear();
    }
    if (this.semanticWorkTree !== val) {
      this.semanticWorkTree = val;
      this.semanticScan = null;
      this.semanticOdexSelected.clear();
    }
    if (this.propChainRoot && this.propChainRoot !== val) {
      this.propChainAlignPreview = null;
    }
    this.fstabConsistencyReport = null;
  }

  public render(): void {
    const appRoot = document.getElementById('app');
    if (!appRoot) return;
    if (this.imeComposing) {
      const ae = document.activeElement;
      if (
        ae instanceof HTMLInputElement &&
        (ae.hasAttribute('data-browse-filter') ||
          ae.hasAttribute('data-adb-pkg-kw') ||
          ae.hasAttribute('data-debloat-filter') ||
          ae.hasAttribute('data-compare-filter-kw') ||
          ae.hasAttribute('data-fastboot-filter'))
      ) {
        return;
      }
    }
    this.pendingRenderAfterTyping = false;

    this.syncActiveToolFromAnchor();

    const activeToolKey =
      this.activeZone === 'projects' && this.projectTab !== 'overview' ? `:${this.getActiveTool(this.projectTab)}` : '';
    const viewKey = `${this.activeZone}:${this.activeZone === 'projects' ? this.projectTab : ''}${activeToolKey}`;
    const sameView = this.lastRenderedViewKey === viewKey;
    const prevScrollTop = sameView
      ? (appRoot.querySelector<HTMLElement>('[data-role="zone-body"]')?.scrollTop ?? 0)
      : 0;
    const prevTreeScroll = appRoot.querySelector<HTMLElement>('.of-ide-tree-scroll')?.scrollTop ?? 0;
    const prevInspScroll = sameView
      ? (appRoot.querySelector<HTMLElement>('.of-ide-inspector-scroll')?.scrollTop ?? 0)
      : 0;
    const prevBoardScrollLeft = sameView
      ? (appRoot.querySelector<HTMLElement>('.of-kanban-board-scroll')?.scrollLeft ?? 0)
      : 0;
    const prevTabsScrollLeft = appRoot.querySelector<HTMLElement>('.of-ide-tabs-scroll')?.scrollLeft ?? 0;

    const openDetailsSummaries = new Set<string>();
    const detailsKeyStates = new Map<string, boolean>();
    appRoot.querySelectorAll<HTMLDetailsElement>('details').forEach((el) => {
      const dKey = el.dataset.detailsKey;
      if (dKey) {
        detailsKeyStates.set(dKey, el.open);
      } else if (el.open) {
        const label = el.querySelector('summary')?.textContent?.trim();
        if (label) openDetailsSummaries.add(label);
      }
    });

    if (!this.state || !this.monet) {
      appRoot.innerHTML = `
        <div style="margin:auto; padding:32px; text-align:center;">
          <h2>OmniForge 安卓改包工作台</h2>
          ${
            this.bannerError
              ? `<div class="of-alert-error"><span>[${esc(this.bannerError.code)}] ${esc(this.bannerError.userMessage)}</span></div>`
              : '<p>正在加载核心服务...</p>'
          }
        </div>`;
      return;
    }

    const { title } = this.getZoneHeaderMeta();
    const sectionTools =
      this.activeZone === 'projects' && this.projectTab !== 'overview' ? SECTION_TOOLS[this.projectTab] : null;
    const activeToolId =
      this.activeZone === 'projects' && this.projectTab !== 'overview' ? this.getActiveTool(this.projectTab) : '';

    appRoot.innerHTML = `
      <div class="of-ide-shell ${this.sidebarCollapsed ? 'left-collapsed' : ''} ${this.ideRightCollapsed ? 'right-collapsed' : ''}" style="--of-ide-left-w:${this.ideLeftWidth}px; --of-ide-right-w:${this.ideRightWidth}px;">
        ${renderIdeTopBarHtml(this)}
        ${renderIdeWorkspaceTabsHtml(this)}

        <div class="of-ide-body">
          ${this.sidebarCollapsed ? '' : `${renderIdeLeftTreeHtml(this)}<div class="of-ide-splitter-v" data-ide-splitter="left" title="拖拽调整项目树宽度"></div>`}

          <main class="of-main-area of-ide-center">
            ${
              sectionTools && sectionTools.length > 1
                ? `<div class="of-ide-subbar">
                    <div class="of-tool-pills" role="tablist" aria-label="${esc(title)}子工具">
                      ${sectionTools
                        .map(
                          (tool) => `
                        <button type="button" role="tab" aria-selected="${tool.id === activeToolId ? 'true' : 'false'}"
                          class="of-tool-pill ${tool.id === activeToolId ? 'active' : ''}" data-section-tool="${esc(tool.id)}">
                          ${esc(tool.label)}
                        </button>`,
                        )
                        .join('')}
                    </div>
                  </div>`
                : ''
            }

            <section class="of-scroll-content" data-role="zone-body">
              <div class="of-zone-container ${this.activeZone === 'app_logs' || this.activeZone === 'device_log' || this.activeZone === 'porting' ? 'of-zone-wide' : ''}">
                ${this.activeZone === 'app_logs' ? '<div data-role="logviewer-mount" style="flex:1; display:flex; flex-direction:column;"></div>' : this.renderZoneContentHtml()}
              </div>
            </section>

            ${renderIdeBottomConsoleHtml(this)}
          </main>

          ${this.ideRightCollapsed ? '' : `<div class="of-ide-splitter-v" data-ide-splitter="right" title="拖拽调整属性检查器宽度"></div>${renderIdeRightInspectorHtml(this)}`}
        </div>

        <footer class="of-task-bar" data-role="task-footer">
          ${buildFooterInnerHtml(this.state.tasks, this.state.appVersion || '', this.state.goVersion || '')}
        </footer>
      </div>
      <div class="of-toast-stack" data-role="alerts-host" aria-live="polite">${this.renderAlertsWithJumpHtml()}</div>
      ${this.showResetConfirm ? renderResetDialogHtml() : ''}
      ${this.showFactoryConfirm ? renderFactoryDialogHtml(this.factoryError, this.factoryResetting, this.factoryConfirmText) : ''}
      ${this.diagExportPreview ? renderDiagnosticExportDialogHtml(this.diagExportPreview, this.diagExporting) : ''}
      ${this.showUpdateApplyConfirm && this.stagedUpdate ? renderUpdateApplyDialogHtml(this.stagedUpdate, this.state.installDir || '', this.state.dataRoot, this.updateApplying) : ''}
      ${
        this.newVersionPromptOpen && this.updateCheck?.updateAvailable
          ? renderNewVersionDialogHtml(
              this.updateCheck,
              this.stagedUpdate,
              this.state.tasks.some(
                (t) => t.kind === 'app_update' && (t.status === 'running' || t.status === 'queued'),
              ),
            )
          : ''
      }
      ${this.feedbackDraft.open ? renderFeedbackModalHtml(this.feedbackDraft, this.state.appVersion || '0.0.0-dev') : ''}
      ${this.onboardingState.open ? renderOnboardingModalHtml(this.onboardingState, this.state.appVersion || '0.0.0-dev') : ''}
      ${this.closePrompt ? renderCloseConfirmDialogHtml(this.closePrompt, this.closePromptRemember) : ''}
      ${this.droppedAnalysis ? this.renderDroppedFileModalHtml(this.droppedAnalysis) : ''}
      ${this.pendingCmdConfirmModal ? renderSchemeCommandConfirmModalHtml(this) : ''}
    `;

    this.bindShellEvents(appRoot);
    bindSchemeCommandConfirmModalEvents(this, appRoot);
    bindIdePanelEvents(this, appRoot);
    const consoleBodyEl = appRoot.querySelector<HTMLElement>('[data-role="ide-console-body"]');
    if (consoleBodyEl) consoleBodyEl.scrollTop = consoleBodyEl.scrollHeight;

    const editor = appRoot.querySelector<HTMLElement>('[data-role="prop-editor"]');
    if (editor) {
      const targetTree = this.getActiveEditWorkTree();
      const force = this.propForceSwitch;
      this.propForceSwitch = false;
      this.propEditor.mount(
        editor,
        targetTree,
        this.schemes.find((s) => s.active)?.document.propLinks ?? [],
        this.partitionWorkTrees,
        (rule, wt) => {
          if (!this.recipeDraftWorkTree) this.recipeDraftWorkTree = wt;
          const dup = this.recipeDraftPropRules.some((r) => r.file === rule.file && r.key === rule.key);
          if (!dup) this.recipeDraftPropRules.push(rule);
          this.render();
        },
        force,
      );
    }

    if (this.activeZone === 'app_logs') {
      const mountPoint = appRoot.querySelector<HTMLElement>('[data-role="logviewer-mount"]');
      if (mountPoint) {
        this.appLogViewer.mount(mountPoint);
      }
    }
    if (this.activeZone === 'device_log') {
      const devMount = appRoot.querySelector<HTMLElement>('[data-role="devicelog-viewer-mount"]');
      if (devMount) {
        this.deviceLogViewer.mount(devMount);
      }
    }
    if (this.activeZone === 'projects' && this.showProjectAudit) {
      const auditMount = appRoot.querySelector<HTMLElement>('[data-role="audit-logviewer-mount"]');
      if (auditMount) {
        this.auditLogViewer.mount(auditMount);
      }
    }
    if (openDetailsSummaries.size > 0 || detailsKeyStates.size > 0) {
      appRoot.querySelectorAll<HTMLDetailsElement>('details').forEach((el) => {
        const dKey = el.dataset.detailsKey;
        if (dKey && detailsKeyStates.has(dKey)) {
          el.open = detailsKeyStates.get(dKey)!;
          return;
        }
        const label = el.querySelector('summary')?.textContent?.trim();
        if (label && openDetailsSummaries.has(label)) {
          el.open = true;
        }
      });
    }
    this.lastRenderedViewKey = viewKey;
    if (sameView && prevScrollTop > 0) {
      const nextBody = appRoot.querySelector<HTMLElement>('[data-role="zone-body"]');
      if (nextBody) nextBody.scrollTop = prevScrollTop;
    }
    if (prevTreeScroll > 0) {
      const el = appRoot.querySelector<HTMLElement>('.of-ide-tree-scroll');
      if (el) el.scrollTop = prevTreeScroll;
    }
    if (sameView && prevInspScroll > 0) {
      const el = appRoot.querySelector<HTMLElement>('.of-ide-inspector-scroll');
      if (el) el.scrollTop = prevInspScroll;
    }
    if (sameView && prevBoardScrollLeft > 0) {
      const el = appRoot.querySelector<HTMLElement>('.of-kanban-board-scroll');
      if (el) el.scrollLeft = prevBoardScrollLeft;
    }
    if (prevTabsScrollLeft > 0) {
      const el = appRoot.querySelector<HTMLElement>('.of-ide-tabs-scroll');
      if (el) el.scrollLeft = prevTabsScrollLeft;
    }
  }

  public getZoneHeaderMeta(): { title: string; subtitle: string } {
    switch (this.activeZone) {
      case 'projects':
        return {
          title: '工程工作台',
          subtitle: PROJECT_SUBTABS.find((t) => t.id === this.projectTab)?.desc || '工作台',
        };
      case 'porting':
        return {
          title: '移植看板',
          subtitle: '输入 · 决策 · 修改 · 输出（自由编排）',
        };
      case 'device_log':
        return {
          title: 'ADB 设备日志',
          subtitle: '只读设备概览 · logcat · 应用审计',
        };
      case 'schemes':
        return {
          title: '方案与管线',
          subtitle: '工程临时 > 当前方案 > 全局',
        };
      case 'settings':
        return {
          title: '设置',
          subtitle: '外观 · 打包 · 目录',
        };
      case 'app_logs':
        return {
          title: '程序运行日志',
          subtitle: this.state?.activeLogDir || '',
        };
    }
  }

  public renderZoneContentHtml(): string {
    switch (this.activeZone) {
      case 'projects':
        return this.renderProjectsZone();
      case 'porting':
        return renderPortingZone(this, true);
      case 'device_log':
        return renderDeviceLogZone(this);
      case 'schemes':
        return renderSchemesZone(this);
      case 'settings':
        return renderSettingsZone(this);
      default:
        return '';
    }
  }

  private getQuickSearchMatches(): { id: string; title: string; groupLabel: string }[] {
    const q = this.featureSearchQuery.trim().toLowerCase();
    if (!q) return [];
    const results: { id: string; title: string; groupLabel: string }[] = [];
    // H2: Search unpacked partition worktrees, boot/vboot dirs, fastboot projects, porting cards
    for (const w of this.partitionWorkTrees) {
      if (`${w.partition} ${w.projectName} ${w.filesystem}`.toLowerCase().includes(q)) {
        results.push({
          id: `dyn:wt:${w.workTree}`,
          title: `${w.partition} · ${w.projectName}`,
          groupLabel: '已解包分区',
        });
      }
    }
    for (const b of this.bootWorkDirs) {
      if (`boot ${b.projectName}`.toLowerCase().includes(q)) {
        results.push({ id: `dyn:boot:${b.workDir}`, title: `boot · ${b.projectName}`, groupLabel: 'Boot 工程' });
      }
    }
    for (const vb of this.vendorBootWorkDirs) {
      if (`vendor_boot ${vb.projectName}`.toLowerCase().includes(q)) {
        results.push({
          id: `dyn:vboot:${vb.workDir}`,
          title: `vendor_boot · ${vb.projectName}`,
          groupLabel: 'Vendor_Boot',
        });
      }
    }
    for (const b of this.portingBoards) {
      for (const c of b.cards) {
        if (`${c.title} ${c.type} ${c.note || ''}`.toLowerCase().includes(q)) {
          results.push({ id: `dyn:card:${b.id}:${c.id}`, title: `${c.title} (${b.name})`, groupLabel: '移植卡片' });
        }
      }
    }
    for (const f of FEATURE_DIRECTORY) {
      if (
        f.title.toLowerCase().includes(q) ||
        f.groupLabel.toLowerCase().includes(q) ||
        f.keywords.toLowerCase().includes(q)
      ) {
        results.push({ id: f.id, title: f.title, groupLabel: f.groupLabel });
      }
    }
    // REQ-06: Live symptom-fix knowledge base matches directly inside Ctrl+K quick search.
    const kbTokens = q.split(/\s+/).filter(Boolean);
    for (const entry of this.kbCache) {
      const hay = [
        entry.id,
        entry.symptom,
        entry.area,
        ...(entry.keywords ?? []),
        ...(entry.checks ?? []).map((c) => `${c.kind} ${c.value}`),
        ...(entry.fixes ?? []),
      ]
        .join(' ')
        .toLowerCase();
      if (kbTokens.every((t) => hay.includes(t))) {
        results.push({
          id: `dyn:kb:${entry.id}`,
          title: `${entry.symptom} (${entry.area})`,
          groupLabel: '症状-修法库',
        });
      }
    }
    return results.slice(0, 12);
  }

  private closeQuickSearchInPlace(): void {
    this.featureSearchQuery = '';
    this.featureSearchActiveIdx = 0;
    document.querySelectorAll<HTMLInputElement>('[data-action="feature-search"]').forEach((inp) => {
      inp.value = '';
    });
    document.querySelectorAll<HTMLElement>('[data-role="quick-search-results"]').forEach((host) => {
      host.innerHTML = '';
    });
  }

  public async jumpToFeatureById(featureId: string): Promise<boolean> {
    if (featureId === 'feedback') {
      this.closeQuickSearchInPlace();
      void this.openFeedbackModal('bug', 'github');
      return true;
    }
    if (featureId === 'onboarding') {
      this.closeQuickSearchInPlace();
      this.openOnboardingModal(0);
      return true;
    }
    if (featureId === 'vintf-align-diff') {
      this.vintfPanelOpen = true;
      const b = this.getActivePortingBoard();
      if (b) {
        if (!this.vintfDonorRoot) {
          const donorCard = b.cards.find((c) => c.enabled && c.type === 'input_donor');
          const d = String(donorCard?.config?.unpackedRoot || donorCard?.config?.sourcePath || '').trim();
          if (d) this.vintfDonorRoot = d;
        }
        if (!this.vintfBaseRoot) {
          const baseCard = b.cards.find((c) => c.enabled && c.type === 'input_base');
          const br = String(baseCard?.config?.unpackedRoot || baseCard?.config?.sourcePath || '').trim();
          if (br) this.vintfBaseRoot = br;
        }
      }
    } else if (featureId === 'knowledge-index') {
      this.kbOpen = true;
      if (!this.kbResult) {
        const res = await Backend.searchKnowledgeBase(this.kbQuery);
        if (res.ok && res.data) {
          this.kbResult = res.data;
          if (!this.kbQuery && res.data.items?.length) this.kbCache = res.data.items;
        }
      }
    } else if (featureId === 'structured-release-notes') {
      this.releaseNotesProOpen = true;
    } else if (featureId === 'flash-templates') {
      this.flashTemplatesOpen = true;
    }
    if (featureId.startsWith('dyn:kb:')) {
      const kbId = featureId.slice('dyn:kb:'.length);
      this.featureSearchQuery = '';
      this.featureSearchActiveIdx = 0;
      this.kbOpen = true;
      this.kbQuery = kbId;
      const res = await Backend.searchKnowledgeBase(kbId);
      if (res.ok && res.data) this.kbResult = res.data;
      if (this.activeZone !== 'porting' && !(await this.switchZone('porting'))) return false;
      this.highlightedAnchor = 'mod-knowledge-base';
      this.render();
      requestAnimationFrame(() => {
        document.getElementById('mod-knowledge-base')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      });
      return true;
    }
    if (featureId.startsWith('dyn:')) {
      this.featureSearchQuery = '';
      this.featureSearchActiveIdx = 0;
      if (featureId.startsWith('dyn:wt:')) {
        if (this.activeZone !== 'projects' && !(await this.switchZone('projects'))) return false;
        const wt = featureId.slice('dyn:wt:'.length);
        this.setActiveEditWorkTree(wt);
        this.projectTab = 'edit';
        this.activeToolByTab.edit = 'mod-prop';
        this.render();
        return true;
      }
      if (featureId.startsWith('dyn:boot:')) {
        if (this.activeZone !== 'projects' && !(await this.switchZone('projects'))) return false;
        const dir = featureId.slice('dyn:boot:'.length);
        this.selectedBootWorkDir = dir;
        this.syncBootWorkDirDraft(dir);
        this.projectTab = 'partitions';
        this.activeToolByTab.partitions = 'mod-boot-studio';
        this.bootStudioSubTab = 'boot';
        this.render();
        return true;
      }
      if (featureId.startsWith('dyn:vboot:')) {
        if (this.activeZone !== 'projects' && !(await this.switchZone('projects'))) return false;
        const dir = featureId.slice('dyn:vboot:'.length);
        this.selectedVendorBootWorkDir = dir;
        this.syncVendorBootWorkDirDraft(dir);
        this.projectTab = 'partitions';
        this.activeToolByTab.partitions = 'mod-boot-studio';
        this.bootStudioSubTab = 'vendor_boot';
        this.render();
        return true;
      }
      if (featureId.startsWith('dyn:card:')) {
        const rest = featureId.slice('dyn:card:'.length);
        const sep = rest.indexOf(':');
        const boardId = sep >= 0 ? rest.slice(0, sep) : rest;
        const cardId = sep >= 0 ? rest.slice(sep + 1) : '';
        const targetBoardId = boardId || this.portingActiveBoardId;
        if (targetBoardId && targetBoardId !== this.portingActiveBoardId) {
          const switched = await this.selectPortingBoard(targetBoardId, cardId);
          if (!switched) return false;
        } else {
          this.portingSelectedCardId = cardId || '';
        }
        this.ideRightCollapsed = false;
        try {
          window.localStorage.setItem('of_ide_right_collapsed', '0');
        } catch {
          // ignore
        }
        if (this.activeZone !== 'porting') {
          return this.switchZone('porting');
        }
        this.render();
        return true;
      }
    }
    const target = FEATURE_DIRECTORY.find((f) => f.id === featureId);
    if (!target) return false;
    if (target.zone !== this.activeZone) {
      if (!(await this.switchZone(target.zone))) return false;
    }
    this.featureSearchQuery = '';
    this.featureSearchActiveIdx = 0;
    if (target.id === 'remote-payload') this.payloadMode = 'remote';
    else if (target.id === 'payload') this.payloadMode = 'local';
    else if (target.id === 'vendor-boot') this.bootStudioSubTab = 'vendor_boot';
    else if (target.id === 'fstab') this.bootStudioSubTab = 'fstab';
    else if (target.id === 'boot-studio' || target.id === 'boot-ko-vermagic') this.bootStudioSubTab = 'boot';
    if (target.zone === 'projects' && target.tab && target.tab !== 'overview' && target.anchor) {
      const toolMap: Record<string, string> = {
        'mod-preflight': 'mod-avb',
        'mod-avb-batch': 'mod-avb',
        'mod-compat-preflight': 'mod-compat',
        'mod-prop-override-chain': 'mod-prop',
      };
      this.activeToolByTab[target.tab] = toolMap[target.anchor] || target.anchor;
    }
    if (target.zone === 'projects' && target.tab) {
      if (this.projectTab === 'overview' && target.tab !== 'overview' && this.showProjectAudit) {
        this.auditLogViewer.unmount();
      }
      this.projectTab = target.tab;
      this.highlightedAnchor = target.anchor || '';
      this.render();
    } else if (target.anchor) {
      this.highlightedAnchor = target.anchor;
      this.render();
    }
    if (target.anchor) {
      requestAnimationFrame(() => {
        const el = document.getElementById(target.anchor!);
        el?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      });
      window.setTimeout(() => {
        if (this.highlightedAnchor === target.anchor) {
          this.highlightedAnchor = '';
          document.getElementById(target.anchor!)?.classList.remove('of-mod-highlight');
        }
      }, 1800);
    }
    return true;
  }

  public renderQuickSearchResultsHtml(): string {
    const q = this.featureSearchQuery.trim();
    if (!q) return '';
    const matches = this.getQuickSearchMatches();
    const activeIdx = matches.length ? Math.max(0, Math.min(this.featureSearchActiveIdx, matches.length - 1)) : 0;
    return `
      <div class="of-quick-results" role="listbox">
        ${
          matches.length
            ? matches
                .map(
                  (m, idx) => `
          <button type="button" role="option" aria-selected="${idx === activeIdx ? 'true' : 'false'}"
            class="of-quick-result-item ${idx === activeIdx ? 'active' : ''}"
            style="${idx === activeIdx ? 'background:var(--md-sys-color-secondary-container); color:var(--md-sys-color-on-secondary-container);' : ''}"
            data-feature-jump="${esc(m.id)}">
            <span>${esc(m.title)}</span>
            <span class="of-badge of-badge-global">${esc(m.groupLabel)}</span>
          </button>
        `,
                )
                .join('')
            : `<div class="of-setting-sub" style="padding:8px 10px;">未匹配到「${esc(this.featureSearchQuery)}」相关功能</div>`
        }
      </div>`;
  }

  public renderProjectsSubNav(): string {
    const resumableCount = this.taskCheckpoints.filter(
      (c) => c.status === 'interrupted' || c.status === 'failed',
    ).length;
    const runningCount = (this.state?.tasks ?? []).filter(
      (t) => t.status === 'running' || t.status === 'queued',
    ).length;

    return `
      <div class="of-subnav-bar" role="navigation" aria-label="工程功能分类">
        <div class="of-subnav-tabs" role="tablist">
          ${PROJECT_SUBTABS.map((tab) => {
            const active = this.projectTab === tab.id;
            const showDot = tab.id === 'overview' && (resumableCount > 0 || runningCount > 0);
            return `
              <button type="button" role="tab" aria-selected="${active ? 'true' : 'false'}"
                class="of-subtab-btn ${active ? 'active' : ''}" data-project-tab="${tab.id}">
                <span>${esc(tab.label)}</span>
                ${showDot ? `<span class="of-subtab-dot" title="有运行中任务或可续做断点"></span>` : ''}
              </button>`;
          }).join('')}
        </div>
        <div class="of-quick-search-wrap">
          <input type="search" class="of-quick-search-input" data-action="feature-search"
            placeholder="快速找功能（如 Root / OFP / payload / AVB / 字体）…"
            value="${esc(this.featureSearchQuery)}" />
          <div data-role="quick-search-results">${this.renderQuickSearchResultsHtml()}</div>
        </div>
      </div>`;
  }

  public renderOverviewKpiStrip(): string {
    const tasks = this.state?.tasks ?? [];
    const runningCount = tasks.filter((t) => t.status === 'running' || t.status === 'queued').length;
    const doneCount = tasks.filter((t) => t.status === 'succeeded').length;
    const resumableCount = this.taskCheckpoints.filter(
      (c) => c.status === 'interrupted' || c.status === 'failed',
    ).length;
    const wsBytes = this.workspaceStorage?.totalBytes ?? 0;
    const wsCount = this.workspaceStorage?.itemCount ?? 0;
    const plugins = this.pluginWorkspace?.plugins ?? [];
    const readyPlugins = plugins.filter((p) => p.status === 'ready').length;

    return `
      <div class="of-kpi-strip" aria-label="工作台实时概览">
        <div class="of-kpi-card">
          <span class="of-kpi-label">后台任务</span>
          <span class="of-kpi-value">${runningCount > 0 ? `${runningCount} 运行中` : '空闲'}</span>
          <span class="of-kpi-sub">已完成 ${doneCount} 项</span>
        </div>
        <div class="of-kpi-card">
          <span class="of-kpi-label">断点续做</span>
          <span class="of-kpi-value" style="${resumableCount > 0 ? 'color:var(--md-sys-color-primary);' : ''}">${resumableCount} 可续做</span>
          <span class="of-kpi-sub">${this.taskCheckpoints.length} 条检查点</span>
        </div>
        <div class="of-kpi-card">
          <span class="of-kpi-label">工程空间</span>
          <span class="of-kpi-value">${formatBytes(wsBytes)}</span>
          <span class="of-kpi-sub">${wsCount} 个目录</span>
        </div>
        <div class="of-kpi-card">
          <span class="of-kpi-label">厂商插件</span>
          <span class="of-kpi-value">${readyPlugins} / ${plugins.length} 就绪</span>
          <span class="of-kpi-sub">三星 · 华为 · OPPO</span>
        </div>
      </div>`;
  }

  public renderSubTabToc(items: { id: string; label: string }[]): string {
    return `
      <div class="of-page-toc" role="navigation" aria-label="本页模块快捷跳转">
        <span class="of-page-toc-label">本页模块：</span>
        ${items.map((it) => `<button type="button" class="of-toc-pill" data-toc-scroll="${esc(it.id)}">${esc(it.label)}</button>`).join('')}
      </div>`;
  }

  public renderProjectsHubGrid(): string {
    const tiles: { step: string; tab: ProjectSubTab; title: string; badge: string; desc: string }[] = [
      {
        step: '01',
        tab: 'packages',
        title: '整包与 OTA',
        badge: '线刷包 · payload · sdat',
        desc: '小米线刷包、OTA payload、sdat 与双包对比',
      },
      {
        step: '02',
        tab: 'partitions',
        title: '分区与镜像',
        badge: 'ext4 / EROFS · Super · Boot',
        desc: '批量解包、自定义回打包、Super 与 Boot/fstab',
      },
      {
        step: '03',
        tab: 'edit',
        title: '改包与注入',
        badge: 'Prop · 精简 · Root · 配方',
        desc: 'Prop 编辑、应用精简、模块导出、Root 与配方',
      },
      {
        step: '04',
        tab: 'verify',
        title: 'AVB 签名',
        badge: 'vbmeta · Footer · 密钥',
        desc: 'AVB 离线重签、密钥库与信任锚',
      },
      {
        step: '05',
        tab: 'plugins',
        title: '厂商插件',
        badge: '三星 · 华为 · OPPO',
        desc: '三星 Odin、华为 UPDATE.APP、OPPO OFP 与实验',
      },
    ];
    return `
      <div class="md3-card">
        <div class="md3-card-header">
          <h2 class="md3-card-title">快捷工作区</h2>
          <span class="of-badge of-badge-scheme">v${esc(this.state?.appVersion ?? '0.0.0-dev')}</span>
        </div>
        <div class="of-hub-grid">
          ${tiles
            .map(
              (t) => `
            <button type="button" class="of-hub-tile" data-project-tab="${t.tab}">
              <div class="of-hub-tile-head">
                <span style="display:inline-flex;align-items:center;"><span class="of-hub-step">${t.step}</span>${esc(t.title)}</span>
                <span class="of-badge of-badge-global">${esc(t.badge)}</span>
              </div>
              <div class="of-hub-tile-desc">${esc(t.desc)}</div>
            </button>
          `,
            )
            .join('')}
        </div>
      </div>`;
  }

  public wrapMod(id: string, body: string): string {
    const hl = this.highlightedAnchor === id ? ' of-mod-highlight' : '';
    return `<div id="${id}" class="of-mod-anchor${hl}">${body}</div>`;
  }

  public renderProjectsZone(): string {
    const st = this.state!;
    const disk = st.projectsDisk;
    const usedRatio =
      disk && disk.totalBytes > 0
        ? Math.min(100, Math.max(0, ((disk.totalBytes - disk.freeBytes) / disk.totalBytes) * 100))
        : 0;

    const latestSelfCheck = st.tasks.find((t) => t.kind === 'self_check' && t.status === 'succeeded' && t.resultData)
      ?.resultData as SelfCheckReport | undefined;
    const lastExperiment = st.tasks.find((t) => t.kind === 'erofs_experiment' && t.resultData)?.resultData as
      | { outputDir: string; routes: { overallPassed: boolean; compressionRetry?: { replacementTool?: string } }[] }
      | undefined;
    const retriedTar = lastExperiment?.routes.find((route) => route.compressionRetry);
    const activeEditTree = this.getActiveEditWorkTree();
    const outRoot = this.unpackOutputRoot || st.settings.paths.projectsDir;

    if (this.projectTab === 'packages') {
      const tool = this.getActiveTool('packages');
      const liveBanner = renderLiveTaskBanner(
        st.tasks,
        new Set([
          'fastboot_preview',
          'fastboot_import',
          'fastboot_extract',
          'fastboot_repack',
          'fastboot_hash_audit',
          'fastboot_factory_checksum_audit',
          'fastboot_avb_sign',
          'fastboot_project_audit',
          'smart_unpack',
          'sdat_zip_batch',
          'payload_extract',
          'payload_remote_extract',
          'payload_generate',
          'sdat_to_img',
          'img_to_sdat',
          'firmware_compare',
        ]),
      );
      if (tool === 'mod-payload')
        return `${liveBanner}${this.wrapMod('mod-payload', renderPayloadCard(this, st.tasks, outRoot))}`;
      if (tool === 'mod-sdat')
        return `${liveBanner}${this.wrapMod('mod-sdat', renderSdatCard(this, st.tasks, outRoot))}`;
      if (tool === 'mod-compare')
        return `${liveBanner}${this.wrapMod('mod-compare', renderComparison(this, st.tasks))}`;
      if (tool === 'mod-compat') return `${liveBanner}${this.wrapMod('mod-compat', renderCompatPreflightCard(this))}`;
      return `${liveBanner}${this.wrapMod('mod-fastboot', this.renderFastbootCard(st.tasks, outRoot))}`;
    }

    if (this.projectTab === 'partitions') {
      const tool = this.getActiveTool('partitions');
      const liveBanner = renderActiveStudioTasksBanner(st.tasks);
      if (tool === 'mod-repack') return `${liveBanner}${renderPartitionStudioCard(this, st.tasks, outRoot, 'repack')}`;
      if (tool === 'mod-super')
        return `${liveBanner}${this.wrapMod('mod-super', renderSuperStudioCard(this, st.tasks, outRoot))}`;
      if (tool === 'mod-boot-studio') return `${liveBanner}${renderBootStudioCard(this, st.tasks, outRoot)}`;
      if (tool === 'mod-browse') return `${liveBanner}${this.wrapMod('mod-browse', this.renderBrowser(st.tasks))}`;
      if (tool === 'mod-composite')
        return `${liveBanner}${this.wrapMod('mod-composite', this.renderCompositeCard(st.tasks, outRoot))}`;
      return `${liveBanner}${renderPartitionStudioCard(this, st.tasks, outRoot, 'unpack')}`;
    }

    if (this.projectTab === 'edit') {
      const tool = this.getActiveTool('edit');
      const liveBanner = renderLiveTaskBanner(
        st.tasks,
        new Set([
          'root_inject',
          'debloat_scan',
          'debloat_module',
          'debloat_remove',
          'slim_repack',
          'sysmodule_build',
          'semantic_gapps',
          'recipe_replay',
          'recipe_batch_replay',
          'ext4_layout',
        ]),
      );
      if (tool === 'mod-debloat')
        return `${liveBanner}${this.wrapMod('mod-debloat', renderDebloatCard(this, st.tasks, activeEditTree, outRoot))}`;
      if (tool === 'mod-sysmodule')
        return `${liveBanner}${this.wrapMod('mod-sysmodule', renderSysModuleCard(this, st.tasks, activeEditTree, outRoot))}`;
      if (tool === 'mod-root')
        return `${liveBanner}${this.wrapMod('mod-root', renderRootInjectCard(this, st.tasks, outRoot))}`;
      if (tool === 'mod-force-adb')
        return `${liveBanner}${this.wrapMod('mod-force-adb', renderForceADBCard(this, activeEditTree, outRoot))}`;
      if (tool === 'mod-semantic')
        return `${liveBanner}${this.wrapMod('mod-semantic', renderSemanticSuiteCard(this, st.tasks, outRoot))}`;
      if (tool === 'mod-apk-tools')
        return `${liveBanner}${this.wrapMod('mod-apk-tools', renderAPKToolsCard(this, st.tasks, outRoot))}`;
      if (tool === 'mod-recipe')
        return `${liveBanner}${this.wrapMod('mod-recipe', renderRecipeCard(this, st.tasks, activeEditTree, outRoot))}`;
      return `${liveBanner}${this.wrapMod('mod-prop', `<div class="md3-card" data-role="prop-editor"></div>${renderPropOverrideChainCard(this)}`)}`;
    }

    if (this.projectTab === 'verify') {
      const liveBanner = renderLiveTaskBanner(st.tasks, new Set(['avb_sign', 'avb_batch_sign', 'avb_inspect']));
      return `${liveBanner}${this.wrapMod('mod-avb', this.renderAVBSigning(st.tasks, outRoot))}`;
    }

    if (this.projectTab === 'plugins') {
      const tool = this.getActiveTool('plugins');
      const liveBanner = renderLiveTaskBanner(st.tasks, new Set(['plugin_task', 'erofs_experiment']));
      if (tool === 'mod-erofs-lab') {
        const erofsLabCard = `
          <div class="md3-card">
            <div class="md3-card-header">
              <div>
                <h2 class="md3-card-title">EROFS 验证实验</h2>
                <p class="md3-card-desc">三路线打包与回读校验</p>
              </div>
            </div>
            <div style="display:flex;gap:8px;flex-wrap:wrap">
              <button type="button" class="md3-btn md3-btn-filled" data-erofs-run="image">选择分区镜像</button>
              <button type="button" class="md3-btn md3-btn-tonal" data-erofs-run="sample">运行内置样本</button>
              <button type="button" class="md3-btn md3-btn-outlined" data-action="pick-tar-tool">${this.tarTool ? '恢复内嵌 Tar 工具' : '选择 MinGW 工具'}</button>
            </div>
            <p class="of-setting-sub">Tar 路线工具　${esc(this.tarTool || '内嵌 Cygwin mkfs.erofs')}</p>
            ${
              lastExperiment
                ? `<p>最近一次回读校验　${lastExperiment.routes.filter((r) => r.overallPassed).length} / ${lastExperiment.routes.length} 条通过</p>
              ${
                retriedTar
                  ? `<p class="of-setting-sub">MinGW 压缩产物回读不一致。${
                      retriedTar.overallPassed
                        ? retriedTar.compressionRetry?.replacementTool === 'embedded_cygwin'
                          ? '内嵌 Cygwin 工具按原压缩参数重打包，回读校验通过。'
                          : '无压缩重试产物回读校验通过。'
                        : 'Tar 路线重试未通过，请查看报告。'
                    }</p>`
                  : ''
              }
              <button type="button" class="md3-btn md3-btn-outlined" data-result-dir="${esc(lastExperiment.outputDir)}">打开报告目录</button>`
                : ''
            }
          </div>`;
        return `${liveBanner}${this.wrapMod('mod-erofs-lab', erofsLabCard)}`;
      }
      return `${liveBanner}${this.wrapMod('mod-plugins', renderPluginHostCard(this, st.tasks, outRoot))}`;
    }

    // Default: 'overview' tab — Bento Command Hub
    return `
      ${this.renderOverviewKpiStrip()}
      <div class="of-bento-split">
        ${this.renderProjectsHubGrid()}
        <div class="of-bento-sticky">
          ${this.wrapMod('mod-checkpoints', renderCheckpointAndAuditCard(this))}
        </div>
      </div>
      ${this.wrapMod(
        'mod-storage',
        `
        <div class="of-grid-2">
          ${renderWorkspaceStorageCard(this)}
          ${renderROMLookupCard(this)}
        </div>
      `,
      )}
      <div class="md3-card">
        <div class="md3-card-header">
          <h2 class="md3-card-title">后台任务记录</h2>
        </div>
        ${
          st.tasks.length === 0
            ? `<div class="of-setting-sub">暂无后台任务</div>`
            : st.tasks
                .slice(0, 8)
                .map(
                  (t) => `
                <div class="of-setting-row">
                  <div style="flex:1; min-width:0;">
                    <div class="of-setting-label">
                      <span>${esc(t.title)}</span>
                      <span class="of-badge of-badge-global md3-mono">${esc(t.id)}</span>
                      <span class="of-badge ${t.status === 'failed' ? 'of-badge-project' : t.status === 'succeeded' ? 'of-badge-scheme' : 'of-badge-global'}">
                        ${esc(taskStatusLabel(t.status))}
                      </span>
                    </div>
                    <div class="of-setting-sub">
                      ${esc(t.stageText)} · ${t.percent.toFixed(0)}% · 耗时 ${t.elapsedMs} ms
                      ${t.error ? ` · [${esc(t.error.code)}] ${esc(t.error.userMessage)}` : ''}
                    </div>
                  </div>
                  ${
                    t.status === 'running' || t.status === 'queued'
                      ? `<button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-cancel-task="${esc(t.id)}">取消任务</button>`
                      : ''
                  }
                </div>`,
                )
                .join('')
        }
      </div>

      <details class="md3-card">
        <summary style="cursor:pointer; font-weight:600; font-size:14.5px;">默认工程目录容量与基础环境自检（展开查看）</summary>
        <div class="of-grid-2" style="margin-top:14px;">
          <div class="md3-card-filled">
            <div class="md3-card-header">
              <h3 class="md3-card-title">默认工程目录与磁盘空间</h3>
              <div style="display:flex; gap:8px; flex-wrap:wrap;">
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="refresh-disk">刷新容量</button>
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="open-projects-dir">打开目录</button>
              </div>
            </div>
            <div class="md3-mono" style="margin-bottom:10px; color:var(--md-sys-color-on-surface-variant); word-break:break-all;">
              ${esc(st.settings.paths.projectsDir)}
            </div>
            ${
              disk
                ? `
                <div class="md3-progress-track" style="margin-bottom:8px;">
                  <div class="md3-progress-fill" style="width:${usedRatio.toFixed(1)}%;"></div>
                </div>
                <div style="display:flex; justify-content:space-between; flex-wrap:wrap; gap:6px; font-size:12.5px; color:var(--md-sys-color-on-surface-variant);">
                  <span>可用：<strong style="color:var(--md-sys-color-on-surface);">${formatBytes(disk.freeBytes)}</strong></span>
                  <span>总计：${formatBytes(disk.totalBytes)} (已用 ${usedRatio.toFixed(1)}%)</span>
                </div>`
                : `<div class="of-setting-sub">磁盘空间信息：未读到</div>`
            }
          </div>

          <div class="md3-card-filled">
            <div class="md3-card-header">
              <h3 class="md3-card-title">基础环境自检</h3>
              <div style="display:flex; gap:8px; flex-wrap:wrap;">
                <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="run-selfcheck">运行自检</button>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="goto-applogs">运行日志</button>
              </div>
            </div>
            ${
              latestSelfCheck
                ? `
                <div style="font-size:12.5px;">
                  <div><strong>通过时间：</strong>${esc(latestSelfCheck.checkedAt)}</div>
                  <div><strong>中文+空格流式 SHA-256：</strong><span class="md3-mono">${esc(latestSelfCheck.unicodeProbeSha256)}</span></div>
                  <div><strong>系统强调色：</strong>${esc(latestSelfCheck.accentSource)}</div>
                </div>`
                : `<div class="of-setting-sub">校验中文空格路径读写与 SHA-256</div>`
            }
          </div>
        </div>
      </details>
    `;
  }

  public renderCompositeCard(tasks: TaskSnapshot[], outputRoot: string): string {
    const scan = tasks.find((task) => task.kind === 'composite_scan');
    const result = scan?.resultData as CompositeScan | undefined;
    const scanId = scan?.id ?? '';
    const selected = this.compositeSelection.scanId === scanId ? this.compositeSelection.indices : new Set<number>();
    const selectedBytes =
      result?.segments.reduce((sum, segment, index) => sum + (selected.has(index) ? segment.availableBytes : 0), 0) ??
      0;
    const busy =
      this.compositeSubmitting ||
      tasks.some(
        (task) => task.kind === 'composite_extract_batch' && (task.status === 'queued' || task.status === 'running'),
      );
    const exports = new Map<number, CompositeExport>();
    let lastBatch: CompositeBatchExport | undefined;
    let lastReplacement: CompositeReplaceExport | undefined;
    for (const task of tasks) {
      if (task.status !== 'succeeded') continue;
      if (task.kind === 'composite_extract_batch') {
        const batch = task.resultData as CompositeBatchExport;
        if (batch.scanId !== scanId) continue;
        lastBatch ??= batch;
        for (const image of batch.images) {
          if (!exports.has(image.segment.offsetBytes)) {
            exports.set(image.segment.offsetBytes, {
              ...image,
              scanId,
              outputDir: batch.outputDir,
              reportDir: batch.reportDir,
            });
          }
        }
      } else if (task.kind === 'composite_extract') {
        const exported = task.resultData as CompositeExport;
        if (exported.scanId === scanId && !exports.has(exported.segment.offsetBytes)) {
          exports.set(exported.segment.offsetBytes, exported);
        }
      } else if (task.kind === 'composite_replace') {
        const replaced = task.resultData as CompositeReplaceExport;
        if (replaced.scanId === scanId) lastReplacement ??= replaced;
      }
    }
    return `<div class="md3-card">
      <div class="md3-card-header">
        <div>
          <h2 class="md3-card-title">镜像分段扫描</h2>
          <p class="md3-card-desc">Raw 镜像 ext4 / super 分段提取与回写</p>
        </div>
        <button type="button" class="md3-btn md3-btn-filled" data-action="scan-composite">选择镜像扫描</button>
      </div>
      ${
        result
          ? `
        <p class="of-setting-sub of-prop-path">${esc(result.sourcePath)} · ${formatBytes(result.sourceBytes)}</p>
        <div class="of-super-controls">
          <p class="of-setting-sub of-prop-path">项目位置　${esc(outputRoot)}</p>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-unpack-output">选择项目位置</button>
        </div>
        ${
          lastBatch
            ? `<div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastBatch.outputDir)}">打开批量成品（${lastBatch.images.length} 段）</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastBatch.reportDir)}">批量校验报告</button>
        </div>`
            : ''
        }
        ${
          lastReplacement
            ? `<div>
          <p>已回写 ext4 · 偏移 0x${lastReplacement.segment.offsetBytes.toString(16).toUpperCase()} · 整图 ${formatBytes(lastReplacement.imageBytes)}</p>
          <p class="of-setting-sub">分段之外的 ${formatBytes(lastReplacement.outsideSegmentBytes)} 已通过 SHA-256 核对。</p>
          ${lastReplacement.filesystemWarning ? `<p class="of-setting-sub">${esc(lastReplacement.filesystemWarning)}</p>` : ''}
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastReplacement.outputDir)}">打开回写成品</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastReplacement.reportDir)}">回写校验报告</button>
          </div>
        </div>`
            : ''
        }
        ${
          result.segments.length
            ? `<form data-composite-batch="${esc(scanId)}" data-composite-busy="${busy}">
          <div class="of-super-controls">
            <button type="submit" class="md3-btn md3-btn-filled md3-btn-sm" ${!selected.size || busy ? 'disabled' : ''}>提取所选分段</button>
            <output class="of-setting-sub" data-composite-selection>${selected.size ? `${selected.size} 段 · ${formatBytes(selectedBytes)}` : '未选择分段'}</output>
          </div>
          <div class="of-super-partitions" tabindex="0" aria-label="镜像分段">
          <table class="of-table">
            <thead><tr><th scope="col"><label><input type="checkbox" data-composite-all> 全选</label></th><th scope="col">格式与名称</th><th scope="col">起始偏移</th><th scope="col">可用大小</th><th scope="col">操作</th></tr></thead>
            <tbody>${result.segments
              .map((segment, index) => {
                const missing = segment.expectedBytes - segment.availableBytes;
                const exported = exports.get(segment.offsetBytes);
                const offset = `0x${segment.offsetBytes.toString(16).toUpperCase()}`;
                return `<tr>
                <td><input type="checkbox" value="${index}" data-composite-select data-available-bytes="${segment.availableBytes}" aria-label="选择 ${offset} 的 ${esc(segment.format)} 分段" ${selected.has(index) ? 'checked' : ''}></td>
                <td>${esc(segment.format)}${segment.label && segment.label !== segment.format ? ` · ${esc(segment.label)}` : ''}
                  ${segment.format === 'super' ? `<div class="of-setting-sub">槽位 0 可提取逻辑分区 ${segment.superReadable} / ${segment.superPartitions ?? 0}${(segment.superDevices ?? 1) > 1 ? ` · 共 ${segment.superDevices} 个物理设备` : ''}</div>` : ''}</td>
                <td class="md3-mono" title="${segment.offsetBytes.toLocaleString()} 字节">${offset}</td>
                <td>${formatBytes(segment.availableBytes)}${missing ? `<div class="of-setting-sub">应有 ${formatBytes(segment.expectedBytes)}，缺 ${formatBytes(missing)}</div>` : ''}</td>
                <td><div class="of-super-controls">
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-composite-segment="${index}" data-composite-scan="${esc(scanId)}">${missing ? '导出可用片段' : '提取镜像'}</button>
                  ${!missing && segment.format === 'ext4' ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-composite-replace="${index}" data-composite-scan="${esc(scanId)}" title="选择同尺寸的 Raw ext4 镜像，生成回写后的整图副本">回写到整图副本</button>` : ''}
                  ${
                    exported
                      ? `
                    ${
                      exported.outputDir !== lastBatch?.outputDir
                        ? `
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(exported.outputDir)}">打开成品</button>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(exported.reportDir)}">校验报告</button>`
                        : ''
                    }
                    ${!missing || segment.format === 'super' ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-use-partition-image="${esc(exported.imagePath)}" data-image-type="${esc(segment.format)}">${segment.format === 'super' ? '预览 super' : '解包文件'}</button>` : ''}
                  `
                      : ''
                  }
                </div></td>
              </tr>`;
              })
              .join('')}</tbody>
          </table>
          </div>
        </form>`
            : '<p class="of-setting-sub" role="status">未发现可识别的 ext4 或 super 分段。</p>'
        }
      `
          : ''
      }
    </div>`;
  }

  public bindCompositeBatch(form: HTMLFormElement): void {
    const scanId = form.dataset.compositeBatch!;
    const choices = Array.from(form.querySelectorAll<HTMLInputElement>('[data-composite-select]'));
    const selectAll = form.querySelector<HTMLInputElement>('[data-composite-all]')!;
    const submit = form.querySelector<HTMLButtonElement>('button[type="submit"]')!;
    const status = form.querySelector<HTMLOutputElement>('[data-composite-selection]')!;
    const alreadyBusy = form.dataset.compositeBusy === 'true';
    const update = () => {
      const selected = choices.filter((input) => input.checked);
      const indices = new Set(selected.map((input) => Number(input.value)));
      const total = selected.reduce((sum, input) => sum + Number(input.dataset.availableBytes), 0);
      this.compositeSelection = { scanId, indices };
      selectAll.checked = selected.length === choices.length;
      selectAll.indeterminate = !!selected.length && !selectAll.checked;
      submit.disabled = !selected.length || alreadyBusy;
      status.textContent = selected.length ? `${selected.length} 段 · ${formatBytes(total)}` : '未选择分段';
    };
    const count = choices.filter((input) => input.checked).length;
    selectAll.checked = count === choices.length;
    selectAll.indeterminate = count > 0 && !selectAll.checked;
    selectAll.addEventListener('change', () => {
      for (const input of choices) input.checked = selectAll.checked;
      update();
    });
    for (const input of choices) input.addEventListener('change', update);
    form.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (submit.disabled || this.compositeSubmitting || this.compositeSelection.scanId !== scanId) return;
      this.compositeSubmitting = true;
      submit.disabled = true;
      try {
        const result = await Backend.extractCompositeSegments(
          scanId,
          [...this.compositeSelection.indices],
          this.unpackOutputRoot,
        );
        if (result.error) this.showError(result.error);
      } finally {
        this.compositeSubmitting = false;
        this.render();
      }
    });
  }

  public async refreshWorkspaceStorage(reRender = true): Promise<void> {
    const res = await Backend.listWorkspaceStorage();
    if (res.ok && res.data) {
      this.workspaceStorage = res.data;
      if (reRender) this.render();
    } else if (res.error && reRender) {
      this.showError(res.error);
    }
  }

  public getLastUnpackWorkTree(): string {
    return (
      (
        this.state?.tasks.find((t) => t.kind === 'partition_unpack' && t.resultData)?.resultData as
          { workTreeDir?: string } | undefined
      )?.workTreeDir ?? ''
    );
  }

  public getActiveEditWorkTree(): string {
    return this.studioWorkTree || this.getLastUnpackWorkTree() || this.partitionWorkTrees[0]?.workTree || '';
  }

  public clearSuperSelectionState(): void {
    this.superSelectedExtract.clear();
    this.superMultiReplacements.clear();
  }

  public hashRows: { name: string; sha256: string; source: string; model?: string; version?: string }[] = [];
  public hashReady = false;
  public hashDraft: Record<string, string> = {};
  public hashPage = 0;
  public hashDelete = '';

  public async updateHashes(action = 'list', payload = ''): Promise<void> {
    const result = await Backend.firmwareHashes(action, payload);
    if (result.error || !result.data) {
      if (action === 'list') this.hashReady = false;
      if (result.error) this.showError(result.error);
      return;
    }
    this.hashReady = true;
    this.hashRows = result.data;
    const lastPage = Math.max(0, Math.ceil(this.hashRows.length / 10) - 1);
    if (action === 'merge' || action === 'add') this.hashPage = lastPage;
    else this.hashPage = Math.max(0, Math.min(this.hashPage, lastPage));
    this.hashDelete = '';
    if (action === 'merge') this.hashDraft = {};
    if (action !== 'list') this.showNotice('哈希库已更新，共 ' + this.hashRows.length + ' 条记录。');
  }

  public hashCard(preview?: FastbootPreview): string {
    const name = preview?.source.split(/[\\/]/).pop() ?? '';
    const named = this.hashRows.find((row) => row.name.toLowerCase() === name.toLowerCase());
    const entry = named ?? this.hashRows.find((row) => row.sha256 === preview?.sha256);
    const mismatch = named && named.sha256 !== preview?.sha256;
    const status = !this.hashReady
      ? '哈希库读取失败，请检查配置'
      : mismatch
        ? '同名摘要冲突，已拦截工程导入'
        : named
          ? '与本地记录一致'
          : entry
            ? '摘要一致，文件名不同'
            : '未收录，来源待核实';
    const btn = (key: string, text: string, disabled = false) =>
      `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-hash-op="${key}"${disabled ? ' disabled' : ''}>${text}</button>`;
    const start = this.hashPage * 10;
    return `<div class="md3-card-filled">
      <h3 class="md3-card-title">本地固件哈希库</h3>
      <p class="of-setting-sub">仅核对本地 SHA-256 记录</p>
      ${
        preview
          ? `<p class="of-prop-path"><strong ${mismatch ? 'style="color:var(--md-sys-color-error)"' : ''}>${status}</strong><br>当前 SHA-256　${esc(preview.sha256)}
      ${entry ? `<br>登记　${esc(entry.name)} · ${esc(entry.source)} · ${esc(entry.model ?? '')} ${esc(entry.version ?? '')}<br>${esc(entry.sha256)}` : ''}</p>`
          : ''
      }
      <details><summary>管理本地记录</summary>
      <p class="of-setting-sub">JSON 数组字段为 name、sha256、source，可选 model 和 version。最多 2000 条，2 MiB。同名冲突会取消整批导入。</p>
      <div class="of-super-controls">
      ${preview ? btn('fill', '填入当前预览的文件名和摘要') : ''}
      ${btn('load', '导入 JSON')}${btn('export', '导出 JSON', this.hashRows.length === 0)}${btn('reload', '刷新')}
      <input type="file" hidden data-hash-file accept=".json"></div>
      <div class="of-super-controls">${Object.entries({
        name: '完整文件名（含扩展名）',
        sha256: 'SHA-256',
        source: '来源或核对依据',
        model: '机型（可选）',
        version: '版本（可选）',
      })
        .map(
          ([k, v]) =>
            `<input class="md3-input" data-hash-key="${k}" aria-label="${v}" placeholder="${v}" value="${esc(this.hashDraft[k] ?? '')}">`,
        )
        .join('')}
      ${btn('save', '登记')}</div>
      <div class="of-super-controls">共 ${this.hashRows.length} 条 ${this.hashPage ? btn('prev', '上一页') : ''} ${start + 10 < this.hashRows.length ? btn('next', '下一页') : ''}</div>
      ${this.hashRows
        .slice(start, start + 10)
        .map(
          (row, i) =>
            `<p class="of-prop-path"><strong>${esc(row.name)}</strong> · ${esc(row.model ?? '')} ${esc(row.version ?? '')} · ${esc(row.source)}<br>${esc(row.sha256)} ${btn(String(start + i), this.hashDelete === row.name ? '确认删除' : '删除')}</p>`,
        )
        .join('')}
      </details></div>`;
  }

  public browseId = '';
  public browseLast?: BrowserPage;
  public browsePending = false;

  public browseState(tasks: TaskSnapshot[]) {
    const job = tasks.find((t) => t.id === this.browseId);
    const busy = this.browsePending || job?.status === 'running' || job?.status === 'queued';
    const page = job?.status === 'succeeded' ? (job.resultData as BrowserPage) : this.browseLast;
    return { busy, page };
  }

  public renderBrowser(tasks: TaskSnapshot[]): string {
    const { busy, page } = this.browseState(tasks);
    const button = (key: string, title: string) =>
      `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-browse="${key}" ${busy ? 'disabled' : ''}>${esc(title)}</button>`;
    const kinds = { dir: '目录', file: '文件', link: '链接', special: '特殊节点' };
    const parts = page && page.directory !== '.' ? page.directory.split('/') : [];
    const bf = this.browseFilter.trim().toLowerCase();
    const visibleBrowseItems = page
      ? page.items.map((item, i) => ({ item, i })).filter(({ item }) => !bf || item.name.toLowerCase().includes(bf))
      : [];
    return `<div class="md3-card" id="partition-browser">
      <div class="md3-card-header"><div>
        <h2 class="md3-card-title">分区只读浏览</h2>
        <p class="md3-card-desc">ext4 / EROFS / Sparse 无需解包直读</p>
      </div>
      <div class="of-super-controls">
        ${page ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-studio-unpack-path="${esc(page.source)}">直接解包此镜像</button>` : ''}
        ${button('pick', page ? '更换镜像' : '选择镜像浏览')}
      </div></div>
      ${busy ? '<p role="status">正在读取镜像…</p>' : ''}
      ${
        page
          ? `<p class="of-setting-sub of-prop-path">${esc(page.source)} · ${esc(page.filesystem)} · ${page.sparse ? 'Sparse' : 'Raw'}</p>
        <div class="of-super-controls">
          ${button('root', '根目录')}
          ${parts.map((name, i) => ' / ' + button('part' + i, name)).join('')}
          ${parts.length ? button('up', '上一级') : ''}
          <input type="search" class="md3-input" style="min-width:min(100%, 190px); max-width:100%;" data-browse-filter placeholder="过滤当前页文件名…" value="${esc(this.browseFilter)}" />
          ${button('close', '关闭浏览')}
        </div>
        ${
          page.file
            ? `<h3 class="of-prop-path">${esc(page.file)}</h3>
          ${
            page.imageDataUrl
              ? `
            <div class="md3-card-filled" style="padding:10px; display:flex; align-items:center; flex-wrap:wrap; gap:12px; margin-bottom:8px;">
              <img src="${esc(page.imageDataUrl)}" alt="${esc(page.file)}" style="max-width:240px; max-height:180px; border-radius:8px; border:1px solid var(--md-sys-color-outline-variant);" />
              <div class="of-setting-sub">图片只读预览 · ${page.imageWidth ?? 0} × ${page.imageHeight ?? 0} · ${esc(page.imageFormat || '')}</div>
            </div>`
              : page.bootAnimPreview
                ? `
            <div class="md3-card-filled" style="padding:10px; margin-bottom:8px;">
              <div class="of-setting-sub" style="margin-bottom:6px;">
                开机动画只读预览 · ${page.bootAnimPreview.width}×${page.bootAnimPreview.height} @ ${page.bootAnimPreview.fps} fps · ${page.bootAnimPreview.frameCount} 帧 · ${page.bootAnimPreview.storeOnly ? 'STORE 无压缩（合规）' : '含压缩条目（建议重压为 STORE）'}
              </div>
              <div style="display:flex; flex-wrap:wrap; gap:8px;">
                ${(page.bootAnimPreview.thumbnails ?? []).map((u, idx) => `<img src="${esc(u)}" alt="frame-${idx}" style="max-width:120px; max-height:120px; border-radius:6px; border:1px solid var(--md-sys-color-outline-variant);" />`).join('')}
              </div>
            </div>`
                : `<pre class="of-browser-text" tabindex="0">${esc(page.text || '（空文件）')}</pre>`
          }`
            : ''
        }
        <div class="of-super-controls">
          <span>共 ${page.total} 项${bf ? `（本页匹配 ${visibleBrowseItems.length} 项）` : ''} · 第 ${page.page + 1} / ${Math.max(1, Math.ceil(page.total / 100))} 页</span>
          ${page.page > 0 ? button('prev', '上一页') : ''}
          ${(page.page + 1) * 100 < page.total ? button('next', '下一页') : ''}
        </div>
        <p class="of-setting-sub">支持预览文本 (≤64 KiB)、图片 (≤4 MiB)、开机动画 (≤32 MiB)</p>
        ${
          page.total
            ? `<div class="of-super-partitions" tabindex="0"><table class="of-table">
          <thead><tr><th>名称</th><th>类型</th><th>大小</th></tr></thead>
          <tbody>${
            visibleBrowseItems.length
              ? visibleBrowseItems
                  .map(({ item, i }) => {
                    const lowName = item.name.toLowerCase();
                    const isImg = /\.(png|jpe?g)$/.test(lowName) && item.size <= 4194304;
                    const isBootAnim =
                      lowName.endsWith('.zip') &&
                      (lowName.includes('bootanimation') || lowName.includes('shutdownanimation')) &&
                      item.size <= 33554432;
                    const clickable =
                      item.kind === 'dir' || (item.kind === 'file' && (item.size <= 65536 || isImg || isBootAnim));
                    return `<tr>
            <td class="of-prop-path">${clickable ? button(String(i), item.name) : esc(item.name)}</td>
            <td>${kinds[item.kind]}</td><td>${item.kind === 'file' ? formatBytes(item.size) : '—'}</td>
          </tr>`;
                  })
                  .join('')
              : '<tr><td colspan="3" class="of-setting-sub">当前页无匹配文件名。</td></tr>'
          }</tbody></table></div>`
            : '<p>此目录为空。</p>'
        }`
          : ''
      }
    </div>`;
  }

  public async reloadDebloatPresets(rerender = true): Promise<void> {
    try {
      const res = await Backend.listDebloatPresets();
      if (!res.ok || !res.data) {
        if (res.error && rerender) this.showError(res.error);
        return;
      }
      this.debloatPresets = res.data;
      if (this.selectedDebloatPresetId && !res.data.some((p) => p.id === this.selectedDebloatPresetId)) {
        this.selectedDebloatPresetId = res.data[0]?.id ?? '';
      } else if (!this.selectedDebloatPresetId && res.data[0]) {
        this.selectedDebloatPresetId = res.data[0].id;
      }
      if (rerender) this.render();
    } catch {
      // Ignore if backend binding is not ready
    }
  }

  public async reloadRecipes(selectId?: string): Promise<void> {
    const res = await Backend.listRecipes();
    if (!res.ok || !res.data) {
      if (res.error) this.showError(res.error);
      return;
    }
    this.recipes = res.data;
    const target = selectId ?? this.selectedRecipeId;
    if (target && this.recipes.some((r) => r.id === target)) {
      this.selectedRecipeId = target;
    } else {
      this.selectedRecipeId = this.recipes[0]?.id ?? '';
    }
    this.render();
  }

  public async reloadPartitionWorkTrees(reRender = true): Promise<void> {
    const res = await Backend.listPartitionWorkTrees();
    if (!res.ok || !res.data) {
      if (res.error && reRender) this.showError(res.error);
      return;
    }
    this.partitionWorkTrees = res.data;
    if (this.studioWorkTree && res.data.some((w) => w.workTree === this.studioWorkTree)) {
      this.studioWorkTreeManual = false;
      this.studioManualFilesystem = '';
      this.studioManualPartition = '';
    } else if (this.studioWorkTree && !this.studioWorkTreeManual) {
      this.studioWorkTree = res.data[0]?.workTree ?? '';
    } else if (!this.studioWorkTree && res.data[0]) {
      this.studioWorkTree = res.data[0].workTree;
    }
    if (reRender) this.render();
  }

  public syncBootWorkDirDraft(workDir: string): void {
    const found = this.bootWorkDirs.find((b) => b.workDir === workDir);
    this.bootRepackCmdline = found?.meta.cmdline ?? '';
    this.bootRepackClearCmdline = false;
    this.bootRepackRamdiskFmt = 'keep';
  }

  public syncVendorBootWorkDirDraft(workDir: string): void {
    const found = this.vendorBootWorkDirs.find((v) => v.workDir === workDir);
    this.vendorBootCmdline = found?.cmdline ?? '';
    this.vendorBootClearCmdline = false;
    this.vendorBootConfig = found?.bootconfig ?? '';
    this.vendorBootUseConfig = false;
    this.vendorBootRamdiskFmt = 'keep';
    this.vendorBootBudget = null;
    if (workDir) {
      void this.refreshVendorBootBudget(workDir);
    }
  }

  public async refreshVendorBootBudget(workDir: string): Promise<void> {
    if (!workDir) return;
    const res = await Backend.inspectVendorBootBudget(workDir, this.vendorBootMaxBytes || 0);
    if (res.ok && res.data && (this.selectedVendorBootWorkDir === workDir || !this.selectedVendorBootWorkDir)) {
      this.vendorBootBudget = res.data;
      this.render();
    }
  }

  public async reloadExternalTools(reRender = true): Promise<void> {
    const res = await Backend.inspectExternalTools();
    if (res.ok && res.data) {
      this.externalTools = res.data;
    } else if (res.error && reRender) {
      this.showError(res.error);
    }
    if (reRender) this.render();
  }

  public async reloadBootWorkDirs(reRender = true, preserveSelected = false, syncDraft = false): Promise<void> {
    const res = await Backend.listBootWorkDirs();
    if (!res.ok || !res.data) {
      if (res.error && reRender) this.showError(res.error);
      return;
    }
    this.bootWorkDirs = res.data;
    if (this.selectedBootWorkDir && !res.data.some((b) => b.workDir === this.selectedBootWorkDir)) {
      if (!preserveSelected) {
        this.selectedBootWorkDir = res.data[0]?.workDir ?? '';
        this.syncBootWorkDirDraft(this.selectedBootWorkDir);
      } else if (syncDraft) {
        this.syncBootWorkDirDraft(this.selectedBootWorkDir);
      }
    } else if (!this.selectedBootWorkDir && res.data[0]) {
      this.selectedBootWorkDir = res.data[0].workDir;
      this.syncBootWorkDirDraft(this.selectedBootWorkDir);
    } else if (syncDraft && this.selectedBootWorkDir) {
      this.syncBootWorkDirDraft(this.selectedBootWorkDir);
    }
    if (reRender) this.render();
  }

  public async reloadVendorBootWorkDirs(reRender = true, preserveSelected = false, syncDraft = false): Promise<void> {
    const res = await Backend.listVendorBootWorkDirs();
    if (!res.ok || !res.data) {
      if (res.error && reRender) this.showError(res.error);
      return;
    }
    this.vendorBootWorkDirs = res.data;
    if (this.selectedVendorBootWorkDir && !res.data.some((v) => v.workDir === this.selectedVendorBootWorkDir)) {
      if (!preserveSelected) {
        this.selectedVendorBootWorkDir = res.data[0]?.workDir ?? '';
        this.syncVendorBootWorkDirDraft(this.selectedVendorBootWorkDir);
      } else if (syncDraft) {
        this.syncVendorBootWorkDirDraft(this.selectedVendorBootWorkDir);
      }
    } else if (!this.selectedVendorBootWorkDir && res.data[0]) {
      this.selectedVendorBootWorkDir = res.data[0].workDir;
      this.syncVendorBootWorkDirDraft(this.selectedVendorBootWorkDir);
    } else if (syncDraft && this.selectedVendorBootWorkDir) {
      this.syncVendorBootWorkDirDraft(this.selectedVendorBootWorkDir);
    }
    if (reRender) this.render();
  }

  public renderDroppedFileModalHtml(analysis: DroppedFileAnalysis): string {
    const kindLabels: Record<string, string> = {
      xiaomi_tgz: '小米线刷包',
      ota_zip_payload: 'OTA 卡刷包 (payload.bin)',
      payload_bin: 'OTA payload.bin',
      ota_zip_sdat: '块级卡刷包 (sdat)',
      sdat_transfer: 'sdat / .dat.br',
      super_img: 'Super 动态分区',
      vendor_boot_img: 'vendor_boot (v3/v4)',
      vendor_boot_workdir: 'vendor_boot 工程目录',
      boot_img: 'Boot / Init_boot',
      boot_workdir: 'Boot 工程目录',
      f2fs_img: 'F2FS 镜像',
      ext4_img: 'ext4 分区镜像',
      erofs_img: 'EROFS 分区镜像',
      vbmeta_img: 'AVB / VBMeta 镜像',
      worktree_dir: '已解包分区目录',
      vendor_plugin: '厂商专用固件',
      directory: '本地目录',
      unknown: '未识别格式',
    };
    const kindPill = kindLabels[analysis.detectedKind] || analysis.detectedKind || '已识别对象';
    return `
      <div class="md3-dialog-backdrop" data-drop-backdrop role="dialog" aria-modal="true" aria-labelledby="drop-dlg-title">
        <div class="md3-dialog of-drop-modal">
          <div class="of-drop-head">
            <div style="min-width:0;">
              <div style="display:flex; align-items:center; gap:8px; flex-wrap:wrap; margin-bottom:6px;">
                <span class="of-drop-kind-pill">${esc(kindPill)}</span>
                ${!analysis.isDir && analysis.sizeBytes > 0 ? `<span class="of-badge of-badge-global md3-mono">${formatBytes(analysis.sizeBytes)}</span>` : ''}
                ${analysis.isDir ? '<span class="of-badge of-badge-global">目录</span>' : ''}
              </div>
              <h3 id="drop-dlg-title" style="margin:0; font-size:16px; word-break:break-all;">${esc(analysis.fileName)}</h3>
            </div>
            <button type="button" class="of-icon-btn" data-action="dismiss-drop-modal" aria-label="关闭弹窗" title="关闭 (Esc)">✕</button>
          </div>

          <div class="of-drop-meta">
            <div style="font-size:13px; font-weight:500;">${esc(analysis.summary)}</div>
            <div class="of-setting-sub md3-mono of-prop-path" style="font-size:11.5px;">${esc(analysis.path)}</div>
            ${
              this.droppedFileRecommendation?.reason
                ? `<div class="of-alert-info" style="margin-top:8px; font-size:12px;">
                    <strong>智能匹配建议：</strong>${esc(this.droppedFileRecommendation.reason)}
                    ${this.droppedFileRecommendation.matchedSchemes?.length ? ` · 命中方案：<code>${esc(this.droppedFileRecommendation.matchedSchemes.join(', '))}</code>` : ''}
                    ${this.droppedFileRecommendation.suggestedPlugin ? ` · 推荐插件：<code>${esc(this.droppedFileRecommendation.suggestedPlugin)}</code>` : ''}
                  </div>`
                : ''
            }
          </div>

          <div class="of-drop-actions">
            ${
              analysis.actions?.length
                ? analysis.actions
                    .map(
                      (act) => `
                  <button type="button" class="md3-btn ${act.primary ? 'md3-btn-filled' : 'md3-btn-tonal'}" data-drop-action="${esc(act.actionId)}">
                    ${esc(act.label)}
                  </button>`,
                    )
                    .join('')
                : '<p class="of-setting-sub" style="margin:0 0 6px;">暂无自动推荐动作，可手动切换到对应工作区打开此文件。</p>'
            }
            <button type="button" class="md3-btn md3-btn-outlined" data-action="dismiss-drop-modal">取消 (Esc)</button>
          </div>
        </div>
      </div>`;
  }

  public async autoSelectPluginForInput(filePath: string, hint?: string): Promise<void> {
    if (!this.pluginWorkspace) {
      await this.reloadPlugins(false);
    }
    const ready = (this.pluginWorkspace?.plugins ?? []).filter((p) => p.status === 'ready');
    if (!ready.length) return;
    const baseName = (filePath.split(/[\\/]/).pop() || filePath).toLowerCase();
    const hintLower = (hint || '').trim().toLowerCase();

    const matchesGlob = (pattern: string, name: string): boolean => {
      const pat = pattern.trim().toLowerCase();
      if (!pat) return false;
      if (!pat.includes('*')) return name === pat;
      const escaped = pat.replace(/[.+?^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*');
      try {
        return new RegExp(`^${escaped}$`, 'i').test(name);
      } catch {
        return false;
      }
    };

    const matched =
      (hintLower ? ready.find((p) => p.fileName.toLowerCase().includes(hintLower)) : undefined) ??
      ready.find((p) => (p.manifest?.format_features ?? []).some((feat) => matchesGlob(feat, baseName)));

    if (matched) {
      this.selectedPluginId = matched.id;
      const supported = matched.manifest?.supported_tasks ?? [];
      if (supported.length > 0 && !supported.includes(this.pluginTaskType)) {
        this.pluginTaskType = supported[0];
      }
    }
  }

  public async handleDroppedAction(actionId: string): Promise<void> {
    const analysis = this.droppedAnalysis;
    this.droppedAnalysis = null;
    if (!analysis) {
      this.render();
      return;
    }
    const p = analysis.path;
    const goProjects = async (tab: ProjectSubTab, toolId: string): Promise<boolean> => {
      if (this.activeZone !== 'projects' && !(await this.switchZone('projects'))) {
        return false;
      }
      this.projectTab = tab;
      if (tab !== 'overview') this.activeToolByTab[tab] = toolId;
      this.highlightedAnchor = toolId;
      this.render();
      return true;
    };

    switch (actionId) {
      case 'fastboot_preview': {
        if (!(await goProjects('packages', 'mod-fastboot'))) return;
        const res = await Backend.previewFastboot(p);
        if (res.error) return this.showError(res.error);
        if (res.data) this.activateFastbootPreview(p, res.data);
        return;
      }
      case 'payload_inspect': {
        if (!(await goProjects('packages', 'mod-payload'))) return;
        this.payloadMode = 'local';
        this.payloadInputPath = p;
        const insp = await Backend.inspectPayload(p);
        if (insp.error) {
          this.payloadInspect = null;
          this.payloadSelectedParts.clear();
          return this.showError(insp.error);
        }
        this.payloadInspect = insp.data ?? null;
        this.payloadSelectedParts = new Set((this.payloadInspect?.partitions ?? []).map((x) => x.name));
        this.render();
        return;
      }
      case 'sdat_inspect': {
        const lower = p.toLowerCase();
        if (!(await goProjects('packages', 'mod-sdat'))) return;
        if (lower.endsWith('.zip')) {
          this.sdatSourceMode = 'zip';
          this.sdatZipPath = p;
          const parts = await Backend.inspectZipSdatPartitions(p);
          if (parts.error) return this.showError(parts.error);
          this.sdatZipPartitions = parts.data ?? [];
          this.sdatZipPartition = this.sdatZipPartitions[0] ?? '';
          this.sdatZipSelectedParts = new Set(this.sdatZipPartitions);
        } else if (lower.endsWith('.transfer.list')) {
          this.sdatSourceMode = 'files';
          this.sdatTransferPath = p;
          const insp = await Backend.inspectSdatTransferList(p);
          if (insp.error) return this.showError(insp.error);
          this.sdatTransferInfo = insp.data ?? null;
          if (insp.data?.dataPath) this.sdatDataPath = insp.data.dataPath;
        } else {
          this.sdatSourceMode = 'files';
          this.sdatDataPath = p;
          const comp = await Backend.inspectCompanionTransferList(p);
          if (comp.ok && comp.data) {
            this.sdatTransferPath = comp.data.transferListPath;
            this.sdatTransferInfo = comp.data;
          }
        }
        this.render();
        return;
      }
      case 'super_preview': {
        if (!(await goProjects('partitions', 'mod-super'))) return;
        const res = await Backend.previewSuper(p, 0);
        if (res.error) return this.showError(res.error);
        this.clearSuperSelectionState();
        this.superSource = p;
        this.superSlot = '0';
        this.superPreviewId = res.data ?? '';
        this.render();
        return;
      }
      case 'partition_unpack': {
        if (!(await goProjects('partitions', 'mod-unpack'))) return;
        const res = await Backend.unpackPartition(p, this.unpackOutputRoot);
        if (res.error) return this.showError(res.error);
        this.showNotice(`已提交分区解包任务：${analysis.fileName}`);
        return;
      }
      case 'browse_partition': {
        if (!(await goProjects('partitions', 'mod-browse'))) return;
        const res = await Backend.browsePartition(p, '.', '', 0);
        if (res.error) return this.showError(res.error);
        this.browseId = res.data ?? '';
        this.render();
        return;
      }
      case 'f2fs_extract': {
        if (!(await goProjects('partitions', 'mod-unpack'))) return;
        const insp = await Backend.inspectF2FSImage(p);
        if (insp.ok && insp.data) this.f2fsInspect = insp.data;
        const res = await Backend.extractF2FSImage(p, this.unpackOutputRoot);
        if (res.error) return this.showError(res.error);
        this.showNotice(`已提交 F2FS 只读提取任务：${analysis.fileName}`);
        return;
      }
      case 'vendor_boot_unpack': {
        if (!(await goProjects('partitions', 'mod-boot-studio'))) return;
        this.bootStudioSubTab = 'vendor_boot';
        if (analysis.isDir) {
          this.selectedVendorBootWorkDir = p;
          if (this.fstabRootDir !== p) {
            this.fstabRootDir = p;
            this.fstabFiles = [];
            this.selectedFstabRelPath = '';
            this.fstabLastPatch = null;
          }
          void this.reloadVendorBootWorkDirs(true, true, true);
          return;
        }
        const res = await Backend.unpackVendorBoot(p, this.unpackOutputRoot);
        if (res.error) return this.showError(res.error);
        this.showNotice(`已提交 vendor_boot 解包任务：${analysis.fileName}`);
        return;
      }
      case 'boot_unpack': {
        if (!(await goProjects('partitions', 'mod-boot-studio'))) return;
        this.bootStudioSubTab = 'boot';
        if (analysis.isDir) {
          this.selectedBootWorkDir = p;
          void this.reloadBootWorkDirs(true, true, true);
          return;
        }
        const res = await Backend.unpackBootImage(p, this.unpackOutputRoot);
        if (res.error) return this.showError(res.error);
        this.showNotice(`已提交 Boot 解包任务：${analysis.fileName}`);
        return;
      }
      case 'root_inject': {
        if (!(await goProjects('edit', 'mod-root'))) return;
        this.rootBootPath = p;
        const insp = await Backend.inspectBootImage(p);
        this.rootBootInfo = insp.ok ? (insp.data ?? null) : null;
        this.render();
        return;
      }
      case 'avb_inspect': {
        if (analysis.detectedKind === 'vbmeta_img') {
          if (!(await goProjects('verify', 'mod-avb'))) return;
          this.avbSignMode = 'vbmeta';
          this.avbSignSource = p;
          this.avbSignPreviewId = '';
          this.chainAnchor = null;
          this.avbSignPartition = '';
          const res = await Backend.inspectVBMetaForSigning(p);
          if (res.error) return this.showError(res.error);
          this.avbSignPreviewId = res.data ?? '';
          this.render();
          return;
        }
        if (!(await goProjects('partitions', 'mod-unpack'))) return;
        const res = await Backend.inspectPartitionAVB(p);
        if (res.error) this.showError(res.error);
        return;
      }
      case 'repack_worktree': {
        if (!(await goProjects('partitions', 'mod-repack'))) return;
        if (this.studioWorkTree !== p) {
          this.repackOutName = '';
        }
        this.studioWorkTree = p;
        this.studioWorkTreeManual = !this.partitionWorkTrees.some((w) => w.workTree === p);
        this.render();
        return;
      }
      case 'prop_edit': {
        if (!(await goProjects('edit', 'mod-prop'))) return;
        this.studioWorkTree = p;
        this.propForceSwitch = true;
        this.render();
        return;
      }
      case 'debloat_scan': {
        if (!(await goProjects('edit', 'mod-debloat'))) return;
        this.debloatWorkTree = p;
        this.debloatSelected.clear();
        this.debloatRemoveConfirmed = false;
        this.debloatLastChecklist = null;
        const res = await Backend.scanDebloatApps(p);
        if (res.error) return this.showError(res.error);
        this.debloatScanId = res.data ?? '';
        this.render();
        return;
      }
      case 'sysmodule_diff': {
        if (!(await goProjects('edit', 'mod-sysmodule'))) return;
        this.sysModWorkTree = p;
        const res = await Backend.diffWorkTreeForModule(p);
        if (res.error) return this.showError(res.error);
        if (res.data) {
          this.sysModDiff = res.data;
          this.sysModSelectedFiles = new Set((res.data.entries ?? []).map((e) => e.relPath));
          this.sysModSelectedProps = new Set((res.data.propChanges ?? []).map((x) => x.key));
          this.render();
        }
        return;
      }
      case 'plugin_input': {
        if (!(await goProjects('plugins', 'mod-plugins'))) return;
        this.pluginInputPath = p;
        await this.autoSelectPluginForInput(p, analysis.pluginHint);
        this.render();
        return;
      }
      default:
        this.render();
    }
  }

  public async reloadPlugins(reRender = true): Promise<void> {
    const res = await Backend.listPlugins();
    if (!res.ok || !res.data) {
      if (res.error && reRender) this.showError(res.error);
      return;
    }
    this.pluginWorkspace = res.data;
    if (!res.data.plugins.some((p) => p.id === this.selectedPluginId)) {
      const firstReady = res.data.plugins.find((p) => p.status === 'ready');
      this.selectedPluginId = firstReady?.id ?? '';
      if (firstReady?.manifest?.supported_tasks?.[0]) {
        this.pluginTaskType = firstReady.manifest.supported_tasks[0];
      }
    }
    if (reRender) this.render();
  }

  public renderSmartUnpackResultCard(res: SmartUnpackResult, title = '智能穿透解包完成'): string {
    const roleLabel = (role: string): string => {
      switch (role) {
        case 'filesystem':
          return '文件系统';
        case 'super':
          return 'Super 容器';
        case 'boot':
          return 'Boot';
        case 'vendor_boot':
          return 'VendorBoot';
        case 'f2fs':
          return 'F2FS';
        case 'vbmeta':
          return 'VBMeta';
        case 'firmware':
          return '底层固件';
        default:
          return role || '其他';
      }
    };
    const statusLabel = (s: SmartUnpackItem['status']): string => {
      switch (s) {
        case 'unpacked':
          return '已解包';
        case 'extracted_only':
          return '仅提取';
        case 'skipped':
          return '已跳过';
        case 'failed':
          return '失败';
      }
    };
    return `
      <div class="md3-card-filled of-smart-unpack-card">
        <div style="display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
          <div style="min-width:0; display:flex; align-items:center; flex-wrap:wrap; gap:6px;">
            <strong>${esc(title)}</strong>
            ${res.sourceLabel ? `<span class="of-setting-sub">${esc(res.sourceLabel)}</span>` : ''}
            <span class="of-badge of-badge-scheme">已解包 ${res.unpackedCount} / ${res.total}</span>
            ${res.extractedCount ? `<span class="of-badge of-badge-global">仅提取 ${res.extractedCount}</span>` : ''}
            ${res.skippedCount ? `<span class="of-badge of-badge-global">跳过 ${res.skippedCount}</span>` : ''}
            ${res.failedCount ? `<span class="of-badge of-badge-project">失败 ${res.failedCount}</span>` : ''}
            ${res.penetratedSuper ? `<span class="of-badge of-badge-scheme">已穿透 super.img</span>` : ''}
          </div>
          ${res.outputDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(res.outputDir)}">打开输出目录</button>` : ''}
        </div>
        ${
          res.items?.length
            ? `
          <div class="of-super-partitions" style="max-height:220px; margin-top:8px;">
            <table class="of-table">
              <thead><tr><th>对象</th><th>类型 / 状态</th><th>详情</th><th>快捷直达</th></tr></thead>
              <tbody>
                ${res.items
                  .map((it) => {
                    const dir = it.workDir || it.projectDir || '';
                    return `<tr>
                    <td class="md3-mono of-prop-path">
                      <strong>${esc(it.partitionName || it.sourceName)}</strong>
                      ${it.parentName ? `<div class="of-setting-sub">来自 ${esc(it.parentName)}</div>` : ''}
                    </td>
                    <td>
                      <span class="of-badge ${it.role === 'filesystem' ? 'of-badge-project' : it.role === 'boot' || it.role === 'vendor_boot' || it.role === 'super' ? 'of-badge-scheme' : 'of-badge-global'}">${esc(roleLabel(it.role))}</span>
                      <span class="of-badge ${it.status === 'failed' ? 'of-badge-project' : it.status === 'unpacked' ? 'of-badge-scheme' : 'of-badge-global'}">${esc(statusLabel(it.status))}</span>
                    </td>
                    <td class="of-setting-sub">
                      ${it.filesystem ? `${esc(it.filesystem.toUpperCase())}` : ''}
                      ${it.fileCount ? ` · ${it.fileCount} 项` : ''}
                      ${it.sizeBytes ? ` · ${formatBytes(it.sizeBytes)}` : ''}
                      ${it.message ? `<div style="${it.status === 'failed' ? 'color:var(--md-sys-color-error);' : ''}">${esc(it.message)}</div>` : ''}
                    </td>
                    <td>
                      <div class="of-super-controls">
                        ${
                          it.role === 'filesystem' && it.workDir
                            ? `
                          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-smart-select-wt="${esc(it.workDir)}">选中工程</button>
                          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-studio-jump-edit="prop" data-wt="${esc(it.workDir)}">Prop 编辑</button>
                          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-studio-jump-edit="debloat" data-wt="${esc(it.workDir)}">应用精简</button>
                        `
                            : ''
                        }
                        ${
                          it.role === 'boot' && it.workDir
                            ? `
                          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-smart-jump-boot="${esc(it.workDir)}">Boot 工程</button>
                        `
                            : ''
                        }
                        ${
                          it.role === 'vendor_boot' && it.workDir
                            ? `
                          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-smart-jump-vboot="${esc(it.workDir)}">VendorBoot / fstab</button>
                        `
                            : ''
                        }
                        ${
                          it.sourcePath && it.role === 'vbmeta'
                            ? `
                          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-inspect-partition-avb="${esc(it.sourcePath)}">检查 AVB</button>
                        `
                            : ''
                        }
                        ${dir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(dir)}">打开目录</button>` : ''}
                      </div>
                    </td>
                  </tr>`;
                  })
                  .join('')}
              </tbody>
            </table>
          </div>
        `
            : ''
        }
      </div>`;
  }

  public renderFastbootCard(tasks: TaskSnapshot[], outputRoot: string): string {
    const preview = tasks.find((task) => task.id === this.fastbootPreviewId)?.resultData as FastbootPreview | undefined;
    const imported = tasks
      .filter((task) => task.kind === 'fastboot_extract' && task.status === 'succeeded')
      .map((task) => task.resultData as FastbootExport)
      .filter((result) => result.previewId === this.fastbootPreviewId);
    const lastSmartFastboot = tasks
      .filter((task) => task.kind === 'smart_unpack' && task.status === 'succeeded' && task.resultData)
      .map((task) => task.resultData as SmartUnpackResult)
      .find((r) => r.origin === 'fastboot_archive' || r.origin === 'fastboot' || r.origin === 'fastboot_project');
    const repacked = tasks
      .filter((task) => task.kind === 'fastboot_repack' && task.status === 'succeeded')
      .map((task) => task.resultData as FastbootRepackResult)
      .find((result) => result.previewId === this.fastbootPreviewId);
    const originalAudit = tasks
      .filter((task) => task.kind === 'fastboot_hash_audit' && task.status === 'succeeded')
      .map((task) => task.resultData as ArchiveHashExport)
      .find((result) => result.previewId === this.fastbootPreviewId);
    const factoryAudit = tasks
      .filter((task) => task.kind === 'fastboot_factory_checksum_audit' && task.status === 'succeeded')
      .map((task) => task.resultData as FactoryChecksumAuditResult)
      .find((result) => result.previewId === this.fastbootPreviewId);
    const factoryAuditBusy = tasks.some(
      (task) =>
        task.kind === 'fastboot_factory_checksum_audit' && (task.status === 'queued' || task.status === 'running'),
    );
    const partitionResults = tasks.flatMap((task) => {
      if (task.status !== 'succeeded') return [];
      if (task.kind === 'ext4_repack' || task.kind === 'ext4_layout') {
        const { partition, imagePath } = task.resultData as Ext4RepackResult | Ext4LayoutResult;
        return [{ partition, imagePath }];
      }
      if (task.kind === 'erofs_repack') {
        const result = task.resultData as ErofsRepackResult;
        return [{ partition: result.partition, imagePath: result.outcome.imagePath }];
      }
      if (task.kind === 'boot_repack') {
        const result = task.resultData as BootRepackExport;
        const base = (result.imagePath.split(/[\\/]/).pop() || 'boot.img').replace(/\.img$/i, '');
        return [{ partition: base, imagePath: result.imagePath }];
      }
      if (task.kind === 'root_inject') {
        const result = task.resultData as RootInjectExport;
        const origBase = (result.result.inputImagePath.split(/[\\/]/).pop() || 'boot.img').replace(/\.img$/i, '');
        return [{ partition: origBase, imagePath: result.result.outputImagePath }];
      }
      return [];
    });
    const latestSuper = tasks.find((task) => task.kind === 'super_repack' && task.status === 'succeeded')
      ?.resultData as SuperRepackResult | undefined;
    const count = this.fastbootReplacements.size;
    const hashConflict = Boolean(
      preview &&
      this.hashRows.some(
        (r) =>
          r.name.toLowerCase() === preview.source.split(/[\\/]/).pop()?.toLowerCase() && r.sha256 !== preview.sha256,
      ),
    );
    const importBusy =
      hashConflict ||
      !this.hashReady ||
      this.fastbootImportSubmitting ||
      tasks.some((task) => task.kind === 'fastboot_import' && (task.status === 'queued' || task.status === 'running'));
    const unpackBusy =
      hashConflict ||
      this.fastbootSmartUnpackSubmitting ||
      tasks.some((task) => task.kind === 'smart_unpack' && (task.status === 'queued' || task.status === 'running'));
    const filterQ = this.fastbootImageFilter.trim().toLowerCase();
    return `
      <div class="md3-card">
        <div class="md3-card-header">
          <div>
            <h2 class="md3-card-title">小米线刷包</h2>
            <p class="md3-card-desc">.tgz / .tar.gz 预览、一键穿透解包与回打包</p>
          </div>
          <button type="button" class="md3-btn md3-btn-filled" data-action="pick-fastboot">选择线刷包</button>
        </div>
        ${this.renderFastbootProjects(tasks)}
        ${this.fastbootSource ? `<p class="of-setting-sub of-prop-path">${esc(this.fastbootSource)}</p>` : ''}
        ${
          preview
            ? `
          ${preview.romInfo ? renderROMInfoSummary(preview.romInfo, '识别到的机型与版本速查') : ''}
          ${renderAVBOverview(preview.avb, '原包 AVB 体检')}
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-avb-trust-anchor">选择可信 AVB 公钥</button>
            ${
              this.avbTrustAnchor
                ? `
              <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="check-fastboot-trust">核对当前预览的信任链</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="clear-avb-trust-anchor">清除已选公钥</button>`
                : ''
            }
          </div>
          ${
            this.avbTrustAnchor
              ? `
            <p class="of-setting-sub of-prop-path">${esc(this.avbTrustAnchor.path)} · RSA-${this.avbTrustAnchor.bits}</p>
            <p class="of-setting-sub of-prop-path">公钥 SHA-256 ${esc(this.avbTrustAnchor.sha256)}</p>`
              : ''
          }
          ${this.fastbootTrustResult ? renderTrustAudit(this.fastbootTrustResult, '当前预览的信任链') : ''}
          ${
            preview.avb.references.some((ref) => ref.kind !== 'chain')
              ? `
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="audit-fastboot-hashes">核对原包 AVB 内容</button>
              ${originalAudit ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(originalAudit.reportDir)}">打开原包摘要报告</button>` : ''}
            </div>`
              : ''
          }
          ${originalAudit ? renderHashAudit(originalAudit, '原包 AVB 内容核对') : ''}
          ${originalAudit?.trust ? renderTrustAudit(originalAudit.trust, '原包报告的信任链') : ''}
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="audit-fastboot-factory-checksums"
              ${factoryAuditBusy ? 'disabled' : ''}>${factoryAuditBusy ? '正在核对厂商清单…' : '核对原包厂商 CRC / MD5'}</button>
            ${factoryAudit ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(factoryAudit.reportDir)}">打开厂商清单报告</button>` : ''}
          </div>
          ${
            factoryAudit
              ? `
            <p class="of-setting-sub">${
              factoryAudit.manifests
                ? `${factoryAudit.manifests} 份清单 · ${factoryAudit.matched} 项一致 · ${factoryAudit.mismatched} 项不一致 · ${factoryAudit.unchecked} 项未核对`
                : '原包没有发现可核对的厂商清单。'
            }</p>
            ${
              factoryAudit.mismatched || factoryAudit.unchecked
                ? `<details open><summary>不一致和未核对的条目</summary>
              <ul>${factoryAudit.entries
                .filter((entry) => entry.status !== 'match')
                .map(
                  (entry) => `<li class="of-prop-path">
                ${esc(entry.manifest)}${entry.entry ? ` · ${esc(entry.entry)}` : ''} · ${
                  entry.reason
                    ? esc(entry.reason)
                    : `清单 ${esc(entry.expected ?? '')}，实测 ${esc(entry.actual ?? '')}`
                }</li>`,
                )
                .join('')}</ul></details>`
                : ''
            }`
              : ''
          }
          <p class="of-setting-sub of-prop-path">项目位置　${esc(outputRoot)}</p>
          <div class="of-super-controls" style="margin-bottom:6px;">
            <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="fastboot-unpack-selected" data-unpack-busy="${unpackBusy}"
              ${!this.fastbootMarks.size || unpackBusy ? 'disabled' : ''}>直接解包勾选分区</button>
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="fastboot-unpack-all"
              ${unpackBusy ? 'disabled' : ''}>一键穿透解包全包</button>
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="fastboot-select-unpackable">智能勾选可解包项</button>
            <label style="display:inline-flex; align-items:center; gap:6px; font-size:12.5px; cursor:pointer;">
              <input type="checkbox" data-fastboot-penetrate-super ${this.fastbootPenetrateSuper ? 'checked' : ''} />
              <span>穿透解包 super.img 内部逻辑分区</span>
            </label>
          </div>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-unpack-output">选择项目位置</button>
            ${this.unpackOutputRoot ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="reset-unpack-output">使用默认位置</button>' : ''}
            <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="import-fastboot-project" data-import-busy="${importBusy}"
              ${!this.fastbootMarks.size || importBusy ? 'disabled' : ''}>仅导入勾选 .img</button>
            <output class="of-setting-sub" data-fastboot-mark-count>${this.fastbootMarks.size} 个已勾选</output>
            <input type="search" class="md3-input" style="min-width:min(100%, 210px); max-width:100%;" data-fastboot-filter placeholder="搜索镜像名（如 boot / super / vbmeta）…" value="${esc(this.fastbootImageFilter)}" />
          </div>
          ${hashConflict ? `<p class="of-setting-sub" style="color:var(--md-sys-color-error); margin-top:6px;">⚠ 当前线刷包与本地哈希库同名记录的 SHA-256 冲突，已拦截解包、提取与工程导入；请展开底部「本地固件哈希库」核对、更新或删除冲突记录后再操作。</p>` : ''}
          ${lastSmartFastboot ? this.renderSmartUnpackResultCard(lastSmartFastboot, '线刷包一键穿透解包完成') : ''}
          <div class="of-super-partitions" tabindex="0" aria-label="线刷包镜像列表">
            <table class="of-table">
              <thead><tr><th scope="col"><label><input type="checkbox" data-fastboot-mark-all> 全选</label></th><th scope="col">包内镜像</th><th scope="col">格式和大小</th><th scope="col">操作</th></tr></thead>
              <tbody>${preview.images
                .map((img) => {
                  const cls = classifyFastbootMember(img);
                  const result = imported.find((item) => item.image.member === img.member);
                  const isSuper = cls.role === 'super';
                  const canUnpack = result?.filesystem === 'ext4' || result?.filesystem === 'erofs';
                  const replacement = this.fastbootReplacements.get(img.member);
                  const avbReference = preview.avb.references.some((ref) => ref.member === img.member);
                  const latestBuilt = isSuper
                    ? latestSuper?.imagePath
                    : partitionResults.find((r) => r.partition.toLowerCase() + '.img' === img.name.toLowerCase())
                        ?.imagePath;
                  const rowHidden = Boolean(
                    filterQ && !img.member.toLowerCase().includes(filterQ) && !img.name.toLowerCase().includes(filterQ),
                  );
                  return `<tr data-fastboot-row data-member="${esc(img.member.toLowerCase())}" data-name="${esc(img.name.toLowerCase())}" ${rowHidden ? 'hidden' : ''}>
                  <td><input type="checkbox" data-fastboot-mark="${esc(img.member)}" aria-label="勾选 ${esc(img.member)}" ${this.fastbootMarks.has(img.member) ? 'checked' : ''}></td>
                  <td class="of-prop-path">
                    <div>
                      <strong>${esc(img.member)}</strong>
                      <span class="of-badge ${cls.badgeClass}" style="margin-left:6px;">${esc(cls.badgeLabel)}</span>
                    </div>
                    ${avbReference ? '<div class="of-setting-sub">原包 AVB 引用</div>' : ''}
                    ${replacement ? `<div class="of-setting-sub of-prop-path">${esc(replacement)}</div>` : ''}
                  </td>
                  <td>${img.formatIssue ? 'Sparse 文件头异常' : img.sparse ? 'Android Sparse' : 'Raw'} · ${formatBytes(img.bytes)}
                    ${img.sparse && !img.formatIssue ? `<div class="of-setting-sub">逻辑 ${formatBytes(img.logicalBytes)}</div>` : ''}
                  </td>
                  <td><div class="of-super-controls">
                    ${
                      result
                        ? `
                      ${
                        isSuper
                          ? `<button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-fastboot-direct-unpack="${esc(img.member)}" ${unpackBusy ? 'disabled' : ''}>穿透解包 super</button>
                        <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-use-partition-image="${esc(result.imagePath)}" data-image-type="super">预览 super</button>`
                          : ''
                      }
                      ${cls.role === 'boot' ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-downstream-boot-unpack="${esc(result.imagePath)}">Boot 拆包</button>` : ''}
                      ${cls.role === 'vendor_boot' ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-downstream-vendor-boot-unpack="${esc(result.imagePath)}">VendorBoot 拆包</button>` : ''}
                      ${!isSuper && canUnpack ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-use-partition-image="${esc(result.imagePath)}" data-image-type="partition">解包分区</button>` : ''}
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-inspect-partition-avb="${esc(result.imagePath)}">检查 AVB</button>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(result.outputDir)}">打开目录</button>`
                        : cls.unpackable
                          ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-fastboot-direct-unpack="${esc(img.member)}" ${unpackBusy ? 'disabled' : ''}>${esc(cls.directBtnLabel)}</button>
                         <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-fastboot-extract="${esc(img.member)}" aria-label="提取 ${esc(img.member)}" ${hashConflict ? 'disabled' : ''}>仅提取</button>`
                          : `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-fastboot-extract="${esc(img.member)}" aria-label="提取 ${esc(img.member)}" ${hashConflict ? 'disabled' : ''}>提取 .img</button>`
                    }
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-fastboot-pick-replacement="${esc(img.member)}"
                      aria-label="更换 ${esc(img.member)} 的替换镜像">${replacement ? '更换镜像' : '选择替换镜像'}</button>
                    ${
                      replacement
                        ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-fastboot-remove-replacement="${esc(img.member)}">取消替换</button>`
                        : latestBuilt
                          ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-fastboot-pick-replacement="${esc(img.member)}" data-built-image="${esc(latestBuilt)}">使用回打包成品</button>`
                          : ''
                    }
                  </div></td>
                </tr>`;
                })
                .join('')}</tbody>
            </table>
          </div>
          ${
            count
              ? (() => {
                  const effectiveFmt = this.effectiveFastbootExportFormat();
                  const isScript = effectiveFmt === 'fastboot_script';
                  const btnText = isScript ? `导出脚本包（${count} 个替换）` : `回打包 .tgz（${count} 个替换）`;
                  return `<div class="of-super-controls">
            <label>导出形式
              <select class="md3-input" data-fastboot-export-format>
                <option value="fastboot_tgz" ${!isScript ? 'selected' : ''}>整线刷包 (.tgz)</option>
                <option value="fastboot_script" ${isScript ? 'selected' : ''}>Fastboot 脚本包（目录，含 images/ 与 flash_all 脚本）</option>
              </select>
            </label>
            <button type="button" class="md3-btn md3-btn-filled" data-action="repack-fastboot">${btnText}</button>
          </div>`;
                })()
              : ''
          }
          ${
            repacked
              ? `
            <p>${
              repacked.outputFormat === 'fastboot_script'
                ? `脚本包目录回读通过 · 总计 ${formatBytes(repacked.sizeBytes)} · 替换 ${repacked.changes.length} 项 · 核对 ${repacked.verifiedMembers} 个文件 · 保留 ${repacked.preservedScripts} 个刷机脚本`
                : `归档回读通过 · ${formatBytes(repacked.sizeBytes)} · 替换 ${repacked.changes.length} 项 · 核对 ${repacked.verifiedMembers} 个归档条目 · 保留 ${repacked.preservedScripts} 个刷机脚本`
            }</p>
            <p class="of-setting-sub of-prop-path">${repacked.outputFormat === 'fastboot_script' ? '文件清单摘要 SHA-256' : 'SHA-256'} ${esc(repacked.sha256)}</p>
            ${repacked.scripts?.length ? `<details ${repacked.outputFormat === 'fastboot_script' ? 'open' : ''}><summary>保留的刷机脚本（${repacked.scripts.length} 个）</summary><ul>${repacked.scripts.map((s) => `<li class="of-prop-path">${esc(s)} · ${esc(describeFlashScript(s))}</li>`).join('')}</ul></details>` : ''}
            ${repacked.checksumUpdates?.length ? `<details><summary>已同步并回读 ${repacked.checksumUpdates.length} 项厂商摘要</summary><ul>${repacked.checksumUpdates.map((item) => `<li class="of-prop-path">${esc(item.manifest)}${item.entry ? ` · ${esc(item.entry)}` : ''} · ${esc(item.target)} · ${item.algorithm === 'sparsecrc32' ? 'Sparse CRC32 / 分片数' : esc(item.algorithm.toUpperCase())} ${esc(item.before)} → ${esc(item.after)}${item.downloadLimit ? `（下载上限 ${formatBytes(item.downloadLimit)}）` : ''}</li>`).join('')}</ul></details>` : ''}
            ${repacked.checksumIssues?.length ? `<details open><summary>厂商清单未同步原因（${repacked.checksumIssues.length} 项）</summary><ul>${repacked.checksumIssues.map((item) => `<li class="of-prop-path">${esc(item.manifest)}${item.entry ? ` · ${esc(item.entry)}` : ''}${item.target ? ` · ${esc(item.target)}` : ''} · ${esc(item.message)}${item.expected ? ` 清单 ${esc(item.expected)}，实测 ${esc(item.actual ?? '')}` : ''}</li>`).join('')}</ul></details>` : ''}
            ${repacked.unchecked.length ? `<details open><summary>未核对事项（${repacked.unchecked.length}）</summary><ul>${repacked.unchecked.map((item) => `<li class="of-prop-path">${esc(item)}</li>`).join('')}</ul></details>` : ''}
            ${renderAVBOverview(repacked.avb.after, '成品 AVB 元数据')}
            ${repacked.avb.hashes.entries.length ? renderHashAudit(repacked.avb.hashes, '成品 AVB 内容核对') : ''}
            ${repacked.avb.beforeTrust ? renderTrustAudit(repacked.avb.beforeTrust, '回打包前的信任链') : ''}
            ${repacked.avb.afterTrust ? renderTrustAudit(repacked.avb.afterTrust, '成品信任链') : ''}
            ${repacked.avb.baseline?.length ? renderFastbootBaseline(repacked.avb.baseline) : ''}
            ${repacked.avb.affected.length ? `<p class="of-setting-sub">替换项涉及原包的 ${new Set(repacked.avb.affected.map((ref) => ref.member)).size} 个 AVB 引用目标。详见校验报告。</p>` : ''}
            ${repacked.avb.rollback.length ? `<p class="of-setting-sub">包内回滚索引对比 ${repacked.avb.rollback.filter((check) => check.result === 'not_decreased').length} 项未下降 / ${repacked.avb.rollback.length} 项替换。</p>` : ''}
            <div class="of-super-controls">
              <button type="button" class="md3-btn md3-btn-outlined" data-result-dir="${esc(repacked.packageDir ?? repacked.outputDir)}">${repacked.outputFormat === 'fastboot_script' ? '打开脚本包目录' : '打开成品目录'}</button>
              <button type="button" class="md3-btn md3-btn-outlined" data-result-dir="${esc(repacked.reportDir)}">打开校验报告目录</button>
            </div>`
              : ''
          }`
            : ''
        }
        <details style="margin-top:12px;" ${hashConflict ? 'open' : ''}>
          <summary style="cursor:pointer; font-weight:600; font-size:13.5px;">
            本地固件哈希库（${this.hashRows.length} 条记录）${hashConflict ? ' · <span style="color:var(--md-sys-color-error);">⚠ 同名摘要冲突</span>' : ''}
          </summary>
          <div style="margin-top:8px;">${this.hashCard(preview)}</div>
        </details>
      </div>`;
  }

  public renderFastbootProjects(tasks: TaskSnapshot[]): string {
    if (!this.fastbootProjects.length) return '';
    const current = this.fastbootProject;
    const baseline = this.fastbootBaseline;
    const hasPreview = tasks.some((task) => task.id === this.fastbootPreviewId && task.status === 'succeeded');
    const auditBusy =
      this.fastbootAuditSubmitting ||
      tasks.some(
        (task) => task.kind === 'fastboot_project_audit' && (task.status === 'queued' || task.status === 'running'),
      );
    const unpackBusy =
      this.fastbootSmartUnpackSubmitting ||
      tasks.some((task) => task.kind === 'smart_unpack' && (task.status === 'queued' || task.status === 'running'));
    return `<details ${current ? 'open' : ''}>
      <summary>已导入的线刷包工程（${this.fastbootProjects.length}）</summary>
      <ul>${this.fastbootProjects
        .map(
          (project) => `<li class="of-prop-path">
        <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-fastboot-open-project="${esc(project.id)}">打开工程</button>
        ${esc(project.source.split(/[\\/]/).at(-1) ?? project.source)} · ${project.imageCount} 个分区 ·
        ${esc(new Date(project.createdAt).toLocaleString('zh-CN'))}
      </li>`,
        )
        .join('')}</ul>
      ${
        current
          ? `<p class="of-setting-sub of-prop-path">${esc(current.directory)}</p>
        <p class="of-setting-sub of-prop-path">原包 ${esc(current.source)} · SHA-256 ${esc(current.sourceSha256)}</p>
        <div class="of-super-controls">
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-fastboot-project-batch-unpack="${esc(current.id)}" ${unpackBusy ? 'disabled' : ''}>一键批量解包工程分区（含穿透 super）</button>
          <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(current.directory)}">打开工程目录</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-fastboot-restore-preview="${esc(current.id)}" ${current.sourceAvailable ? '' : 'disabled'}>恢复原包预览</button>
          <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-fastboot-project-audit="${esc(current.id)}"
            ${current.sourceAvailable && !auditBusy ? '' : 'disabled'}>${auditBusy ? '原包体检进行中…' : '原包体检'}</button>
          ${this.avbTrustAnchor ? `<span class="of-setting-sub" title="${esc(this.avbTrustAnchor.sha256)}">已选可信公钥 ${esc(this.avbTrustAnchor.sha256.slice(0, 16))}…</span>` : ''}
          ${
            !hasPreview
              ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-avb-trust-anchor">选择可信 AVB 公钥</button>
          ${this.avbTrustAnchor ? '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="clear-avb-trust-anchor">清除已选公钥</button>' : ''}`
              : ''
          }
          ${current.sourceAvailable ? '' : '<span class="of-setting-sub">原包路径当前不可用</span>'}
        </div>
        ${baseline?.projectId === current.id ? renderFastbootProjectBaseline(baseline) : ''}
        <ul>${current.images
          .map((entry) => {
            const cls = classifyFastbootMember({ ...entry.image, filesystem: entry.filesystem });
            return `<li class="of-prop-path">
          ${esc(entry.image.member)} · ${formatBytes(entry.image.bytes)}
          ${
            entry.available
              ? `
            ${
              entry.filesystem === 'ext4' || entry.filesystem === 'erofs'
                ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm"
              data-fastboot-project-unpack="${esc(entry.path)}" data-project-dir="${esc(current.directory)}">解包到工程</button>`
                : ''
            }
            ${
              cls.role === 'super'
                ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm"
              data-downstream-smart-unpack="${esc(entry.path)}">穿透解包 super</button>
              <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm"
              data-use-partition-image="${esc(entry.path)}" data-image-type="super">预览 super</button>`
                : ''
            }
            ${
              cls.role === 'boot'
                ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm"
              data-downstream-boot-unpack="${esc(entry.path)}">拆包 Boot</button>`
                : ''
            }
            ${
              cls.role === 'vendor_boot'
                ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm"
              data-downstream-vendor-boot-unpack="${esc(entry.path)}">拆包 vendor_boot</button>`
                : ''
            }
          `
              : '<span class="of-setting-sub">文件已缺失或大小变化</span>'
          }
        </li>`;
          })
          .join('')}</ul>`
          : ''
      }
    </details>`;
  }

  public rememberFastbootBaseline(baseline: FastbootProjectBaseline): void {
    if (baseline.projectId !== this.fastbootProject?.id) return;
    if (!this.fastbootBaseline || Date.parse(baseline.checkedAt) >= Date.parse(this.fastbootBaseline.checkedAt)) {
      this.fastbootBaseline = baseline;
    }
  }

  public activateFastbootPreview(source: string, previewId: string, marks: string[] = []): void {
    this.fastbootSource = source;
    this.fastbootPreviewId = previewId;
    this.fastbootTrustResult = null;
    this.fastbootReplacements.clear();
    this.fastbootMarks.clear();
    for (const member of marks) this.fastbootMarks.add(member);
    this.render();
  }

  public effectiveFastbootExportFormat(): 'fastboot_tgz' | 'fastboot_script' {
    if (this.fastbootExportFormat) return this.fastbootExportFormat;
    return this.state?.effective.outputFormat.value === 'fastboot_script' ? 'fastboot_script' : 'fastboot_tgz';
  }

  public renderAVBSigning(tasks: TaskSnapshot[], outputRoot: string): string {
    const mode = this.avbSignMode;
    const isFooter = mode === 'footer';
    const isUpdate = mode === 'update';
    const result = tasks
      .filter((task) => task.kind === 'avb_sign' && task.status === 'succeeded')
      .map((task) => task.resultData as AVBSignResult)
      .find(
        (item) =>
          Boolean(item.footer) === isFooter &&
          (!isFooter || Boolean(item.footer?.sparse) === this.sparseFooter) &&
          Boolean(item.hashUpdate) === isUpdate,
      );
    const preview = tasks.find((task) => task.id === this.avbSignPreviewId && task.status === 'succeeded')
      ?.resultData as AVBImageInspection | undefined;
    const descriptors = preview?.kind === 'vbmeta' && !preview.sparse ? (preview.metadata?.descriptors ?? []) : [];
    const targets = descriptors.filter(
      (desc) =>
        (desc.kind === 'hash' || desc.kind === 'hashtree' || desc.kind === 'chain') &&
        descriptors.filter((other) => other.partition === desc.partition).length === 1,
    );
    const chain = targets.find((desc) => desc.kind === 'chain' && desc.partition === this.avbSignPartition);
    const treeTarget = targets.some((desc) => desc.kind === 'hashtree' && desc.partition === this.avbSignPartition);
    const busy = tasks.some(
      (task) => task.kind === 'avb_sign' && (task.status === 'queued' || task.status === 'running'),
    );
    const key = this.avbSigningKey;
    const stored = this.storedAVBKeys.find((item) => item.path === key?.path);
    const recentBuilt: { label: string; path: string }[] = [];
    for (const t of tasks) {
      if (t.status !== 'succeeded' || !t.resultData) continue;
      if (t.kind === 'ext4_repack' || t.kind === 'ext4_layout') {
        const r = t.resultData as Ext4RepackResult | Ext4LayoutResult;
        if (r.imagePath) recentBuilt.push({ label: `${r.partition} (ext4)`, path: r.imagePath });
      } else if (t.kind === 'erofs_repack') {
        const r = t.resultData as ErofsRepackResult;
        if (r.outcome?.imagePath) recentBuilt.push({ label: `${r.partition} (EROFS)`, path: r.outcome.imagePath });
      } else if (t.kind === 'boot_repack') {
        const r = t.resultData as BootRepackExport;
        if (r.imagePath) recentBuilt.push({ label: `${r.imagePath.split(/[\\/]/).pop()} (Boot)`, path: r.imagePath });
      } else if (t.kind === 'root_inject') {
        const r = t.resultData as RootInjectExport;
        if (r.result?.outputImagePath)
          recentBuilt.push({
            label: `${r.result.outputImagePath.split(/[\\/]/).pop()} (Root)`,
            path: r.result.outputImagePath,
          });
      }
    }

    return `
      <div class="md3-card">
        <div class="md3-card-header">
          <div>
            <h2 class="md3-card-title">AVB 离线签名与密钥库</h2>
            <p class="md3-card-desc">${
              isFooter
                ? 'Raw / Sparse 分区 Footer 签名'
                : isUpdate
                  ? '更新 vbmeta 摘要、哈希树或链公钥'
                  : '重签独立 Raw vbmeta（支持 --flags）'
            }</p>
          </div>
          <span class="of-badge of-badge-scheme">纯离线 RSA 签名</span>
        </div>

        ${
          isFooter || isUpdate
            ? `<div class="of-alert-info" style="margin:0 0 12px; font-size:12px;">
                <strong>AVB 原分区大小校验提醒：</strong>重签分区 Footer 或更新 vbmeta 哈希时，输出镜像大小<strong>必须与原分区物理容量保持一致（不可超限）</strong>，否则 Bootloader 校验将直接拒绝启动或 fastboot 刷入失败。
              </div>`
            : ''
        }

        <div class="of-bento-split of-bento-split-58">
          <div style="display:flex; flex-direction:column; gap:12px;">
            <div class="md3-card-filled" style="display:flex; flex-direction:column; gap:10px;">
              <div class="of-param-grid" style="margin:0;">
                <label class="of-param-field">
                  <strong>签名类型</strong>
                  <select class="md3-input" data-avb-sign-mode>
                    <option value="vbmeta" ${mode === 'vbmeta' ? 'selected' : ''}>独立 vbmeta</option>
                    <option value="footer" ${isFooter ? 'selected' : ''}>分区 Footer（哈希 / 哈希树）</option>
                    <option value="update" ${isUpdate ? 'selected' : ''}>更新 vbmeta 分区摘要或链公钥</option>
                  </select>
                </label>
                ${
                  mode === 'vbmeta'
                    ? `<label class="of-param-field">
                  <strong>验证标志 (--flags)</strong>
                  <select class="md3-input" data-avb-sign-flags>
                    <option value="keep" ${this.avbSignFlags === 'keep' ? 'selected' : ''}>保留原标志</option>
                    <option value="0" ${this.avbSignFlags === '0' ? 'selected' : ''}>0 · 启用全部校验</option>
                    <option value="1" ${this.avbSignFlags === '1' ? 'selected' : ''}>1 · --flags 1（仅禁用 hashtree）</option>
                    <option value="2" ${this.avbSignFlags === '2' ? 'selected' : ''}>2 · --flags 2（仅禁用 verification）</option>
                    <option value="3" ${this.avbSignFlags === '3' ? 'selected' : ''}>3 · --flags 3（同时禁用 hashtree 与 verification）</option>
                  </select>
                </label>`
                    : ''
                }
                ${
                  isFooter
                    ? `<label class="of-param-field">
                  <strong>输出格式</strong>
                  <select class="md3-input" data-footer-format>
                    <option value="raw" ${!this.sparseFooter ? 'selected' : ''}>Raw</option>
                    <option value="sparse" ${this.sparseFooter ? 'selected' : ''}>Android Sparse</option>
                  </select>
                </label>`
                    : ''
                }
                ${
                  isUpdate && targets.length
                    ? `<label class="of-param-field">
                  <strong>目标分区</strong>
                  <select class="md3-input" data-avb-sign-partition>
                    <option value="">请选择</option>
                    ${targets.map((desc) => `<option value="${esc(desc.partition)}" ${desc.partition === this.avbSignPartition ? 'selected' : ''}>${esc(desc.partition)} · ${desc.kind === 'chain' ? '链公钥' : desc.kind === 'hashtree' ? '哈希树' : '哈希'}</option>`).join('')}
                  </select>
                </label>`
                    : ''
                }
              </div>

              <div class="of-super-controls">
                <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="pick-sign-vbmeta">${isFooter ? '选择原镜像模板' : '选择独立 vbmeta'}</button>
                ${mode !== 'vbmeta' ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-sign-payload">${isFooter ? '选择修改后的分区内容' : chain ? '选择子 vbmeta' : '选择替换分区镜像'}</button>` : ''}
                ${
                  mode !== 'vbmeta' && recentBuilt.length
                    ? `
                  <select class="md3-input" data-avb-quick-payload>
                    <option value="">快捷选用最近打包/Root 成品…</option>
                    ${recentBuilt
                      .slice(0, 12)
                      .map(
                        (b) =>
                          `<option value="${esc(b.path)}" ${b.path === this.avbSignPayload ? 'selected' : ''}>${esc(b.label)}</option>`,
                      )
                      .join('')}
                  </select>`
                    : ''
                }
              </div>

              ${this.avbSignSource ? `<div class="of-setting-sub of-prop-path">${isFooter ? '原镜像模板' : '原 vbmeta'}：${esc(this.avbSignSource)}</div>` : ''}
              ${mode !== 'vbmeta' && this.avbSignPayload ? `<div class="of-setting-sub of-prop-path">替换分区镜像：${esc(this.avbSignPayload)}</div>` : ''}
              ${mode === 'vbmeta' && this.avbSignFlags !== 'keep' ? `<p class="of-setting-sub" style="margin:0;">仅改写 vbmeta 头部 flags 字段（bit0=禁用 hashtree，bit1=禁用 verification），保留原描述符与回滚参数，不修改任何镜像内的 fstab。需解锁 Bootloader。</p>` : ''}
              ${isFooter ? `<p class="of-setting-sub" style="margin:0;">替换线刷包分区时请沿用原包格式。Sparse 输入按展开后的完整块签名，跳过的块按零读取。${this.sparseFooter ? '输出时需要额外的临时空间存放一份 Raw 整图。' : ''}</p>` : ''}
              ${isUpdate && preview && !targets.length ? '<p class="of-setting-sub" style="margin:0;">请选择含有唯一目标分区描述符的 Raw 独立 vbmeta。</p>' : ''}
              ${
                chain
                  ? `
                <div style="padding:8px 10px; border-radius:9px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.08);">
                  <div class="of-setting-sub of-prop-path">原链公钥 SHA-256 ${esc(chain.publicKeySha256 ?? '')} · 回滚位置 ${chain.rollbackLocation}</div>
                  <div class="of-setting-sub" style="margin:4px 0 6px;">请核对子镜像所属分区，选择与其签名对应的可信 AVB 公钥和原上级私钥。</div>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-child-anchor">选择可信子公钥</button>
                  ${this.chainAnchor ? `<div class="of-setting-sub of-prop-path" style="margin-top:4px;">新链公钥 SHA-256 ${esc(this.chainAnchor.sha256)}</div>` : ''}
                </div>`
                  : ''
              }
              ${isUpdate && treeTarget ? '<p class="of-setting-sub" style="margin:0;">请选择已签名且无 FEC 的 Raw 或 Sparse 哈希树分区。算法、盐值和验证标志需与上级描述符一致。</p>' : ''}

              <div class="of-super-controls" style="padding-top:6px; border-top:1px solid rgba(var(--md-sys-rgb-on-surface),0.08);">
                <button type="button" class="md3-btn md3-btn-filled" data-action="sign-vbmeta"
                  ${this.avbSignSource && (mode === 'vbmeta' || this.avbSignPayload) && (!isUpdate || this.avbSignPartition) && (!chain || this.chainAnchor) && key && !busy ? '' : 'disabled'}>${busy ? '正在签名并回读校验…' : '签名并回读校验'}</button>
                ${
                  mode !== 'vbmeta' && this.avbSignSource && this.avbSignPayload
                    ? `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="avb-check-size-guard">校验原分区大小上限</button>`
                    : ''
                }
                <span class="of-setting-sub of-prop-path" style="flex:1;">成品位置：${esc(outputRoot)}</span>
              </div>
              ${
                this.avbSizeGuardResult
                  ? `<div class="${this.avbSizeGuardResult.oversized ? 'of-alert-error' : 'of-alert-info'}" style="font-size:12px;">
                      ${esc(this.avbSizeGuardResult.summary)}
                    </div>`
                  : ''
              }
            </div>

            ${
              preview?.metadata
                ? `
              <div class="md3-card-filled">
                <strong style="display:block; margin-bottom:6px;">源 VBMeta 结构预览</strong>
                ${renderAVBOverview({ vbmeta: [{ member: preview.path.split(/[\\/]/).pop() || 'vbmeta', metadata: preview.metadata }], references: [] })}
              </div>
            `
                : ''
            }
          </div>

          <div class="of-bento-sticky">
            <div class="md3-card-filled">
              <div style="display:flex; justify-content:space-between; align-items:center; gap:8px; margin-bottom:8px;">
                <strong style="font-size:14px;">本地 DPAPI 加密密钥库 (${this.storedAVBKeys.length})</strong>
                <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="pick-vbmeta-key">选择 RSA 私钥</button>
              </div>
              ${
                this.storedAVBKeys.length
                  ? `
                <label class="of-param-field" style="margin-bottom:8px;">
                  <strong>快捷选用已保存密钥</strong>
                  <select class="md3-select md3-input" data-avb-keyring>
                    <option value="">选择已保存的密钥…</option>
                    ${this.storedAVBKeys
                      .map(
                        (item) => `<option value="${esc(item.sha256)}" ${item === stored ? 'selected' : ''}>
                      ${item.knownTestKey ? 'AOSP 测试密钥 · ' : ''}${esc(item.sha256.slice(0, 16))}…${esc(item.sha256.slice(-8))}
                    </option>`,
                      )
                      .join('')}
                  </select>
                </label>
              `
                  : '<p class="of-setting-sub" style="margin:0 0 8px;">暂无已存密钥，选择 RSA 私钥后可加密保存。</p>'
              }

              ${
                key
                  ? `
                <div style="padding:10px 12px; border-radius:10px; background:var(--md-sys-color-surface-container-low); border:1px solid rgba(var(--md-sys-rgb-on-surface),0.09); margin-top:6px;">
                  <div style="display:flex; justify-content:space-between; align-items:center; gap:6px;">
                    <strong style="font-size:12.5px;">${stored ? '已启用本地加密密钥' : `已选私钥 (RSA-${key.bits})`}</strong>
                    <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="clear-vbmeta-key">清除</button>
                  </div>
                  <div class="of-setting-sub md3-mono of-prop-path" style="margin:4px 0; font-size:11px;">SHA-256 ${esc(key.sha256)}</div>
                  ${key.knownTestKey ? '<p class="of-alert-error" role="alert" style="margin:6px 0;">已选择 AOSP 测试密钥</p>' : ''}
                  <div class="of-super-controls" style="margin-top:6px;">
                    ${
                      stored
                        ? this.removingAVBKey === stored.sha256
                          ? `
                      <span class="of-setting-sub">移除加密副本后需重新导入原私钥。</span>
                      <button type="button" class="md3-btn md3-btn-danger md3-btn-sm" data-action="remove-avb-key">确认移除</button>
                      <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="cancel-remove-avb-key">取消</button>`
                          : '<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-action="ask-remove-avb-key">从密钥库移除</button>'
                        : this.storedAVBKeys.some((item) => item.sha256 === key.sha256)
                          ? '<span class="of-setting-sub">该指纹已在本地密钥库中。</span>'
                          : `<button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="save-avb-key">保存到本地密钥库</button>
                           <span class="of-setting-sub" style="font-size:11px;">由当前 Windows 账户 DPAPI 加密，恢复出厂时清除。</span>`
                    }
                  </div>
                </div>`
                  : ''
              }
            </div>

            ${
              result
                ? `
              <div class="md3-card-filled">
                <div style="font-weight:700; font-size:13.5px; color:var(--of-ok); margin-bottom:4px;">签名回读校验通过</div>
                <div class="of-setting-sub">${esc(result.after.algorithm)} · 回滚索引 ${esc(result.after.rollbackIndex)}${result.after.flags || result.flagsUpdate ? ` · flags ${esc(describeAVBFlags(result.after.flags))}` : ''}</div>
                ${result.flagsUpdate ? `<div class="of-setting-sub" style="margin-top:4px;">标志位变更 ${esc(describeAVBFlags(result.flagsUpdate.before))} → ${esc(describeAVBFlags(result.flagsUpdate.after))}（未修改 fstab）</div>` : ''}
                ${result.footer ? `<div class="of-setting-sub" style="margin-top:4px;">分区 ${esc(result.footer.partition)} · 数据 ${formatBytes(result.footer.after.originalBytes)} · 内容摘要一致</div>` : ''}
                ${
                  result.footer?.sparse
                    ? `<div class="of-setting-sub">Sparse ${formatBytes(result.imageBytes)} · 展开 ${formatBytes(result.footer.logicalBytes)}</div>
                  <div class="of-setting-sub md3-mono of-prop-path" style="font-size:11px;">展开 SHA-256 ${esc(result.footer.logicalSha256)}</div>`
                    : ''
                }
                ${
                  result.footer?.hashtree
                    ? `<div class="of-setting-sub">哈希树一致 · ${esc(result.footer.hashtree.algorithm)} · ${formatBytes(Number(result.footer.hashtree.treeBytes))}</div>
                  <div class="of-setting-sub md3-mono of-prop-path" style="font-size:11px;">根摘要 ${esc(result.footer.content.actual ?? '')}</div>`
                    : ''
                }
                ${
                  result.hashUpdate?.kind === 'chain'
                    ? `<div class="of-setting-sub of-prop-path" style="margin-top:4px;">${esc(result.hashUpdate.partition)} · 链公钥通过<br>原 ${esc(result.hashUpdate.originalDigest)}<br>新 ${esc(result.hashUpdate.replacementDigest)}</div>`
                    : result.hashUpdate
                      ? `<div class="of-setting-sub" style="margin-top:4px;">分区 ${esc(result.hashUpdate.partition)} · ${esc(result.hashUpdate.algorithm)} · ${formatBytes(Number(result.hashUpdate.originalBytes))} → ${formatBytes(Number(result.hashUpdate.replacementBytes))}${result.hashUpdate.footerVerified ? ' · Footer 已核对' : ''}</div>
                  ${result.hashUpdate.kind === 'hashtree' ? `<div class="of-setting-sub">哈希树 ${formatBytes(Number(result.hashUpdate.originalTreeBytes))} → ${formatBytes(Number(result.hashUpdate.replacementTreeBytes))}</div>` : ''}
                  <div class="of-setting-sub md3-mono of-prop-path" style="font-size:11px;">${result.hashUpdate.kind === 'hashtree' ? '新根摘要' : '新摘要'} ${esc(result.hashUpdate.replacementDigest)}</div>`
                      : ''
                }
                ${result.key.knownTestKey ? '<p class="of-alert-error" style="margin:6px 0;">成品使用 AOSP 测试密钥</p>' : ''}
                <div class="of-setting-sub md3-mono of-prop-path" style="margin:6px 0; font-size:11px;">成品 SHA-256 ${esc(result.imageSha256)}</div>
                <div class="of-super-controls">
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(result.outputDir)}">打开签名成品</button>
                  <button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(result.reportDir)}">打开签名报告</button>
                </div>
              </div>
            `
                : `
              <div class="md3-card-filled">
                <div style="font-weight:700; font-size:13.5px; margin-bottom:4px;">签名检验结果</div>
                <p class="of-setting-sub" style="margin:0;">签名完成后显示回读校验与 SHA-256。</p>
              </div>
            `
            }
          </div>
        </div>
      </div>

      <!-- D1: Pre-Flash Anti-Bootloop Health Audit -->
      <div class="md3-card" id="mod-preflight" style="margin-top:12px;">
        <div class="md3-card-header">
          <div>
            <h2 class="md3-card-title">刷前防卡米红黄绿灯总预检</h2>
            <p class="md3-card-desc">一键汇总检测 shared_blocks · EROFS 压缩兼容性 · Super 空间预算 · fstab 匹配 · 调试标志残留</p>
          </div>
          <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="preflight-run-audit">立即运行全套防卡米体检</button>
        </div>
        ${
          this.preFlashAuditReport
            ? (() => {
                const pf = this.preFlashAuditReport;
                const badgeLbl =
                  pf.overallStatus === 'red' ? '红灯拦截' : pf.overallStatus === 'yellow' ? '黄灯提醒' : '绿灯通过';
                return `<div class="of-preflight-lights">
                  <span class="of-pf-pill is-${pf.overallStatus}">${badgeLbl}</span>
                  <span class="of-setting-sub">${esc(pf.summary)}（绿 ${pf.greenCount} · 黄 ${pf.yellowCount} · 红 ${pf.redCount}）</span>
                </div>
                <div style="display:flex; flex-direction:column; gap:6px; margin-top:8px;">
                  ${pf.items
                    .map(
                      (it) => `<div class="of-preflight-row is-${it.status}">
                        <div style="display:flex; justify-content:space-between; align-items:center; gap:8px;">
                          <strong>${esc(it.title)}</strong>
                          <span class="of-badge of-badge-global">${esc(it.category)}</span>
                        </div>
                        <div class="of-setting-sub" style="margin-top:2px;">${esc(it.detail)}${it.suggestion ? ` · <strong>建议：</strong>${esc(it.suggestion)}` : ''}</div>
                      </div>`,
                    )
                    .join('')}
                </div>`;
              })()
            : '<p class="of-setting-sub" style="margin:0;">点击右上角按钮，自动结合当前活动工作树、最近打包镜像、Super 空间与 fstab 进行防卡米综合评估。</p>'
        }
      </div>

      <!-- D3: Batch vbmeta Multi-Partition Chain Sign Queue -->
      <div class="md3-card" id="mod-avb-batch" style="margin-top:12px;">
        <div class="md3-card-header">
          <div>
            <h2 class="md3-card-title">vbmeta 多分区批量链式重签队列</h2>
            <p class="md3-card-desc">同时修改了 boot / vendor_boot / dtbo / system 等多个分区时，一次性依次更新描述符并重签 vbmeta</p>
          </div>
          <div class="of-super-controls">
            <button type="button" class="md3-btn md3-btn-tonal md3-btn-sm" data-action="avb-batch-add">+ 添加替换分区</button>
            <button type="button" class="md3-btn md3-btn-filled md3-btn-sm" data-action="avb-batch-run"
              ${this.avbSignSource && this.avbSigningKey && this.avbBatchQueue.length > 0 && !tasks.some((t) => t.kind === 'avb_batch_sign' && (t.status === 'queued' || t.status === 'running')) ? '' : 'disabled'}>批量更新并重签 (${this.avbBatchQueue.length})</button>
          </div>
        </div>
        ${
          this.avbBatchQueue.length > 0 && (!this.avbSignSource || !this.avbSigningKey)
            ? '<p class="of-setting-sub" style="margin:0 0 8px; color:var(--of-warn);">请先在上方选好「原 vbmeta」与「RSA 私钥」，即可点击「批量更新并重签」。</p>'
            : ''
        }
        ${
          this.avbBatchQueue.length
            ? `<div class="of-super-partitions" style="max-height:170px; margin:0;">
                <table class="of-table">
                  <thead><tr><th style="width:140px;">分区名</th><th>替换镜像路径</th><th style="width:68px;">操作</th></tr></thead>
                  <tbody>${this.avbBatchQueue
                    .map(
                      (q, idx) =>
                        `<tr><td><input type="text" class="md3-input md3-mono" style="height:28px; width:125px;" data-avb-batch-part="${idx}" value="${esc(q.partition)}" /></td><td class="md3-mono of-prop-path" style="font-size:11.5px;">${esc(q.replacementPath)}</td><td><button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-avb-batch-rm="${idx}">移除</button></td></tr>`,
                    )
                    .join('')}</tbody>
                </table>
              </div>`
            : '<p class="of-setting-sub" style="margin:0;">上方先选好「原 vbmeta」与「RSA 私钥」，再点击「+ 添加替换分区」加入待批量更新的分区镜像。</p>'
        }
        ${(() => {
          const lastBatch = tasks.find((t) => t.kind === 'avb_batch_sign' && t.status === 'succeeded')?.resultData as
            { outputDir?: string; imagePath?: string; summary?: string } | undefined;
          if (!lastBatch) return '';
          return `<div class="of-alert-info" style="margin-top:10px; display:flex; justify-content:space-between; align-items:center; flex-wrap:wrap; gap:8px;">
            <div>
              <strong>${esc(lastBatch.summary || '批量链式重签完成')}</strong>
              ${lastBatch.imagePath ? `<div class="of-setting-sub md3-mono of-prop-path" style="font-size:11px;">${esc(lastBatch.imagePath)}</div>` : ''}
            </div>
            ${lastBatch.outputDir ? `<button type="button" class="md3-btn md3-btn-outlined md3-btn-sm" data-result-dir="${esc(lastBatch.outputDir)}">打开批量签名成品目录</button>` : ''}
          </div>`;
        })()}
      </div>`;
  }

  public isSchemeDraftDirty(): boolean {
    if (!this.selectedSchemeId) {
      return (
        this.schemeDraftDoc !== null ||
        this.schemeDraftYaml.trim() !== '' ||
        Object.keys(this.schemeStepParamDrafts).length > 0
      );
    }
    const found = this.schemes.find((item) => item.id === this.selectedSchemeId);
    if (!found) {
      return (
        this.schemeDraftDoc !== null ||
        this.schemeDraftYaml.trim() !== '' ||
        Object.keys(this.schemeStepParamDrafts).length > 0
      );
    }
    if (this.schemeDraftYaml !== found.rawYaml) return true;
    if (this.schemeDraftDoc && JSON.stringify(this.schemeDraftDoc) !== JSON.stringify(found.document)) {
      return true;
    }
    for (const [idxStr, rawText] of Object.entries(this.schemeStepParamDrafts)) {
      const idx = Number(idxStr);
      const savedStep = found.document.pipeline?.[idx];
      const savedJson =
        savedStep?.params && Object.keys(savedStep.params).length ? JSON.stringify(savedStep.params) : '';
      if (rawText.trim() !== savedJson.trim()) {
        return true;
      }
    }
    return false;
  }

  public selectSchemeForEditor(id: string): void {
    this.schemeStepParamDrafts = {};
    const found = this.schemes.find((item) => item.id === id);
    if (!found) {
      this.selectedSchemeId = '';
      this.schemeDraftYaml = '';
      this.schemeDraftDoc = null;
      return;
    }
    this.selectedSchemeId = found.id;
    this.schemeDraftYaml = found.rawYaml;
    this.schemeDraftDoc = JSON.parse(JSON.stringify(found.document)) as SchemeDocument;
    this.schemeValidationNotice = '';
    this.schemeValidationError = '';
    this.schemeDryRunReport = null;
    this.deletingSchemeId = '';
  }

  public async reloadSchemes(selectId?: string, force = false): Promise<void> {
    const res = await Backend.listSchemes();
    if (!res.ok || !res.data) {
      if (res.error) this.showError(res.error);
      return;
    }
    const hadDirtyDraft = !force && this.isSchemeDraftDirty();
    this.schemes = res.data;
    if (selectId !== undefined) {
      if (selectId && this.schemes.some((s) => s.id === selectId)) {
        this.selectSchemeForEditor(selectId);
      } else if (this.schemes.length > 0) {
        this.selectSchemeForEditor(this.schemes[0].id);
      } else {
        this.selectSchemeForEditor('');
      }
      this.render();
      return;
    }
    if (hadDirtyDraft) {
      if (this.selectedSchemeId && !this.schemes.some((s) => s.id === this.selectedSchemeId)) {
        this.selectedSchemeId = '';
        this.showNotice('当前正在编辑的方案已被移除，已将未保存草稿保留为新建草稿。');
      }
      this.render();
      return;
    }
    const targetId = this.selectedSchemeId;
    if (targetId && this.schemes.some((s) => s.id === targetId)) {
      this.selectSchemeForEditor(targetId);
    } else if (this.schemes.length > 0 && !this.selectedSchemeId) {
      this.selectSchemeForEditor(this.schemes[0].id);
    }
    this.render();
  }

  private bindFooterEvents(scope: ParentNode): void {
    scope.querySelectorAll<HTMLButtonElement>('[data-cancel-task]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const id = btn.dataset.cancelTask;
        if (!id) return;
        const res = await Backend.cancelTask(id);
        if (!res.ok && res.error) this.showError(res.error);
      });
    });
  }

  private bindShellEvents(root: HTMLElement): void {
    // Sidebar & IDE shell navigation
    root.querySelectorAll('[data-action="toggle-sidebar"]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.sidebarCollapsed = !this.sidebarCollapsed;
        try {
          window.localStorage.setItem('of_sidebar_collapsed', this.sidebarCollapsed ? '1' : '0');
        } catch {
          // Ignore storage restrictions
        }
        this.render();
      });
    });

    root.querySelector<HTMLSelectElement>('[data-action="sidebar-switch-wt"]')?.addEventListener('change', (ev) => {
      const val = (ev.currentTarget as HTMLSelectElement).value;
      if (!val) return;
      this.setActiveEditWorkTree(val);
      this.render();
    });

    root.querySelector('[data-action="quick-toggle-theme"]')?.addEventListener('click', () => {
      markUserChosenTheme(true);
      const nextMode = this.monet?.isDark ? 'light' : 'dark';
      void this.saveSettings((d) => {
        d.appearance.themeMode = nextMode;
        if (d.appearance.seedColorSource === 'system') {
          d.appearance.seedColorSource = 'custom';
          d.appearance.customSeedHex = this.monet?.seedHex || '#E87A24';
        }
      });
    });

    root.querySelectorAll<HTMLElement>('[data-zone]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const target = btn.dataset.zone as NavZone | undefined;
        if (target) void this.switchZone(target);
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-sidebar-project-tab]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const nextTab = btn.dataset.sidebarProjectTab as ProjectSubTab | undefined;
        if (!nextTab) return;
        if (this.activeZone !== 'projects') {
          if (!(await this.switchZone('projects'))) return;
        }
        if (this.projectTab === 'overview' && nextTab !== 'overview' && this.showProjectAudit) {
          this.auditLogViewer.unmount();
        }
        this.projectTab = nextTab;
        this.featureSearchQuery = '';
        this.featureSearchActiveIdx = 0;
        this.highlightedAnchor = '';
        this.render();
        const body = document.querySelector<HTMLElement>('[data-role="zone-body"]');
        if (body) body.scrollTop = 0;
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-section-tool]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const toolId = btn.dataset.sectionTool;
        if (!toolId || this.activeZone !== 'projects' || this.projectTab === 'overview') return;
        this.activeToolByTab[this.projectTab] = toolId;
        this.featureSearchQuery = '';
        this.featureSearchActiveIdx = 0;
        this.highlightedAnchor = '';
        this.render();
        const body = document.querySelector<HTMLElement>('[data-role="zone-body"]');
        if (body) body.scrollTop = 0;
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-nav]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const target = btn.dataset.nav as NavZone;
        if (target) this.switchZone(target);
      });
    });

    root.querySelectorAll<HTMLElement>('[data-action="goto-applogs"]').forEach((el) => {
      el.addEventListener('click', () => this.switchZone('app_logs'));
    });

    root.querySelector('[data-action="goto-updates"]')?.addEventListener('click', async () => {
      if (!(await this.switchZone('settings'))) return;
      requestAnimationFrame(() => {
        document.getElementById('settings-updates')?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      });
    });

    root.querySelector('[data-action="refresh-applogs"]')?.addEventListener('click', async () => {
      const res = await Backend.queryAppLogs({
        minLevel: 'DEBUG',
        tag: '',
        keyword: '',
        useRegex: false,
        afterId: 0,
        limit: 2000,
      });
      if (res.ok && res.data) this.appLogViewer.setEntries(res.data);
    });

    const alertsHost = root.querySelector<HTMLElement>('[data-role="alerts-host"]');
    if (alertsHost) {
      this.bindAlertToastHost(alertsHost);
    }

    // Projects Zone actions
    root.querySelector('[data-action="refresh-disk"]')?.addEventListener('click', async () => {
      if (!this.state) return;
      const res = await Backend.queryDiskSpace(this.state.settings.paths.projectsDir);
      if (!res.ok && res.error) {
        this.showError(res.error);
        return;
      }
      this.state.projectsDisk = res.data;
      this.render();
    });

    root.querySelector('[data-action="open-projects-dir"]')?.addEventListener('click', async () => {
      if (!this.state) return;
      const res = await Backend.openDirectory(this.state.settings.paths.projectsDir);
      if (!res.ok && res.error) this.showError(res.error);
    });

    root.querySelector('[data-action="run-selfcheck"]')?.addEventListener('click', async () => {
      const res = await Backend.runFoundationSelfCheck();
      if (!res.ok && res.error) this.showError(res.error);
    });

    root.querySelectorAll<HTMLButtonElement>('[data-erofs-run]').forEach((button) => {
      button.addEventListener('click', async () => {
        const sample = button.dataset.erofsRun === 'sample';
        let source = '';
        if (!sample) {
          const picked = await Backend.pickImageToolFile(false);
          if (picked.error) return this.showError(picked.error);
          if (!picked.data) return;
          source = picked.data;
        }
        const queued = await Backend.runErofsExperiment(source, this.tarTool, sample);
        if (queued.error) this.showError(queued.error);
      });
    });
    root.querySelector('[data-action="pick-tar-tool"]')?.addEventListener('click', async () => {
      if (this.tarTool) this.tarTool = '';
      else {
        const picked = await Backend.pickImageToolFile(true);
        if (picked.error) return this.showError(picked.error);
        this.tarTool = picked.data ?? '';
      }
      this.render();
    });
    root.querySelectorAll('[data-action="pick-unpack-output"]').forEach((button) => {
      button.addEventListener('click', async () => {
        const current = this.unpackOutputRoot || this.state?.settings.paths.projectsDir || '';
        const picked = await Backend.pickDirectoryDialog('选择项目的存放位置', current);
        if (picked.error) return this.showError(picked.error);
        if (!picked.data) return;
        this.unpackOutputRoot = picked.data;
        this.render();
      });
    });
    root.querySelectorAll('[data-action="reset-unpack-output"]').forEach((button) => {
      button.addEventListener('click', () => {
        this.unpackOutputRoot = '';
        this.render();
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-browse]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const { busy, page } = this.browseState(this.state?.tasks ?? []);
        if (busy) return;
        const op = btn.dataset.browse!;
        if (op === 'close') {
          this.browseLast = undefined;
          this.browseId = '';
          this.render();
          return;
        }
        let source = page?.source ?? '';
        let dir = page?.directory ?? '.';
        let leaf = '';
        let index = 0;
        const parts = dir === '.' ? [] : dir.split('/');
        if (op === 'pick') {
          const picked = await Backend.pickImageToolFile(false);
          if (picked.error) return this.showError(picked.error);
          if (!picked.data) return;
          source = picked.data;
          dir = '.';
        } else if (!page) return;
        else if (op === 'root') dir = '.';
        else if (op === 'up') dir = parts.slice(0, -1).join('/') || '.';
        else if (op.startsWith('part')) dir = parts.slice(0, Number(op.slice(4)) + 1).join('/');
        else if (op === 'prev' || op === 'next') index = page.page + (op === 'next' ? 1 : -1);
        else {
          const item = page.items[Number(op)];
          if (!item) return;
          if (item.kind === 'dir') dir = [...parts, item.name].join('/');
          else {
            leaf = item.name;
            index = page.page;
          }
        }
        this.browseLast = page;
        this.browsePending = true;
        this.render();
        try {
          const queued = await Backend.browsePartition(source, dir, leaf, index);
          if (queued.error) return this.showError(queued.error);
          this.browseId = queued.data ?? '';
        } finally {
          this.browsePending = false;
          this.render();
        }
      });
    });
    root.querySelector('[data-action="unpack-image"]')?.addEventListener('click', async () => {
      const outputRoot = this.unpackOutputRoot;
      const picked = await Backend.pickImageToolFile(false);
      if (picked.error) return this.showError(picked.error);
      if (!picked.data) return;
      const queued = await Backend.unpackPartition(picked.data, outputRoot);
      if (queued.error) this.showError(queued.error);
    });
    root.querySelector('[data-action="scan-composite"]')?.addEventListener('click', async () => {
      const picked = await Backend.pickImageToolFile(false);
      if (picked.error) return this.showError(picked.error);
      if (!picked.data) return;
      const result = await Backend.scanCompositeImage(picked.data);
      if (result.error) this.showError(result.error);
    });
    root.querySelectorAll<HTMLButtonElement>('[data-composite-segment]').forEach((button) => {
      button.addEventListener('click', async () => {
        const result = await Backend.extractCompositeSegment(
          button.dataset.compositeScan!,
          Number(button.dataset.compositeSegment),
          this.unpackOutputRoot,
        );
        if (result.error) this.showError(result.error);
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-composite-replace]').forEach((button) => {
      button.addEventListener('click', async () => {
        const picked = await Backend.pickImageToolFile(false);
        if (picked.error) return this.showError(picked.error);
        if (!picked.data) return;
        const result = await Backend.replaceCompositeSegment(
          button.dataset.compositeScan!,
          Number(button.dataset.compositeReplace),
          picked.data,
          this.unpackOutputRoot,
        );
        if (result.error) this.showError(result.error);
      });
    });
    const compositeBatch = root.querySelector<HTMLFormElement>('[data-composite-batch]');
    if (compositeBatch) this.bindCompositeBatch(compositeBatch);
    root.querySelectorAll<HTMLButtonElement>('[data-inspect-partition-avb]').forEach((button) => {
      button.addEventListener('click', async () => {
        let source = button.dataset.inspectPartitionAvb;
        if (!source) {
          const picked = await Backend.pickImageToolFile(false);
          if (picked.error) return this.showError(picked.error);
          source = picked.data;
        }
        if (!source) return;
        const result = await Backend.inspectPartitionAVB(source);
        if (result.error) this.showError(result.error);
      });
    });
    root.querySelector<HTMLSelectElement>('[data-avb-sign-mode]')?.addEventListener('change', (ev) => {
      this.avbSignMode = (ev.currentTarget as HTMLSelectElement).value as typeof this.avbSignMode;
      this.avbSignFlags = 'keep';
      this.avbSignSource = '';
      this.avbSignPayload = '';
      this.avbSignPreviewId = '';
      this.avbSizeGuardResult = null;
      this.chainAnchor = null;
      this.avbSignPartition = '';
      this.render();
    });
    root.querySelector<HTMLSelectElement>('[data-avb-sign-flags]')?.addEventListener('change', (ev) => {
      this.avbSignFlags = (ev.currentTarget as HTMLSelectElement).value as typeof this.avbSignFlags;
      this.render();
    });
    root.querySelector<HTMLSelectElement>('[data-avb-sign-partition]')?.addEventListener('change', (ev) => {
      this.chainAnchor = null;
      this.avbSignPayload = '';
      this.avbSizeGuardResult = null;
      this.avbSignPartition = (ev.currentTarget as HTMLSelectElement).value;
      this.render();
    });
    root.querySelector<HTMLSelectElement>('[data-footer-format]')?.addEventListener('change', (ev) => {
      this.sparseFooter = (ev.currentTarget as HTMLSelectElement).value === 'sparse';
      this.render();
    });
    root.querySelector('[data-action="pick-sign-vbmeta"]')?.addEventListener('click', async () => {
      const mode = this.avbSignMode;
      const picked = await Backend.pickImageToolFile(false);
      if (picked.error) return this.showError(picked.error);
      if (!picked.data || mode !== this.avbSignMode) return;
      if (mode === 'update') this.avbSignPayload = '';
      this.avbSignSource = picked.data;
      this.avbSignPreviewId = '';
      this.avbSizeGuardResult = null;
      this.chainAnchor = null;
      this.avbSignPartition = '';
      this.render();
      if (mode === 'update' || mode === 'vbmeta') {
        const preview = await Backend.inspectVBMetaForSigning(picked.data);
        if (this.avbSignSource !== picked.data || this.avbSignMode !== mode) return;
        if (preview.error) return this.showError(preview.error);
        this.avbSignPreviewId = preview.data ?? '';
        this.render();
      }
    });
    root.querySelector('[data-action="pick-child-anchor"]')?.addEventListener('click', async () => {
      const target = this.avbSignPartition;
      const picked = await Backend.pickAVBTrustAnchor();
      if (picked.error) return this.showError(picked.error);
      if (target !== this.avbSignPartition || !picked.data) return;
      this.chainAnchor = picked.data;
      this.render();
    });
    root.querySelector('[data-action="pick-sign-payload"]')?.addEventListener('click', async () => {
      const mode = this.avbSignMode;
      const picked = await Backend.pickImageToolFile(false);
      if (picked.error) return this.showError(picked.error);
      if (!picked.data || mode !== this.avbSignMode) return;
      this.avbSignPayload = picked.data;
      this.avbSizeGuardResult = null;
      this.render();
    });
    root.querySelector('[data-action="pick-vbmeta-key"]')?.addEventListener('click', async () => {
      const picked = await Backend.pickAVBSigningKey();
      if (picked.error) return this.showError(picked.error);
      if (!picked.data) return;
      this.removingAVBKey = '';
      this.avbSigningKey = picked.data;
      this.render();
    });
    root.querySelector<HTMLSelectElement>('[data-avb-keyring]')?.addEventListener('change', (event) => {
      const sha = (event.currentTarget as HTMLSelectElement).value;
      this.removingAVBKey = '';
      this.avbSigningKey = this.storedAVBKeys.find((key) => key.sha256 === sha) ?? null;
      this.render();
    });
    root.querySelector('[data-action="save-avb-key"]')?.addEventListener('click', async () => {
      const key = this.avbSigningKey;
      if (!key) return;
      await this.busyOps.run('avb:save-key', async () => {
        this.render();
        const saved = await Backend.saveAVBKey(key);
        if (saved.error) {
          this.showError(saved.error);
          return;
        }
        if (!saved.data) return;
        if (!this.storedAVBKeys.some((k) => k.sha256 === saved.data!.sha256)) {
          this.storedAVBKeys.push(saved.data);
        }
        if (this.avbSigningKey === key) this.avbSigningKey = saved.data;
        this.showNotice('密钥已加密保存，重启后可从本地密钥库选用。');
      });
      this.render();
    });
    root.querySelector('[data-action="ask-remove-avb-key"]')?.addEventListener('click', () => {
      this.removingAVBKey = this.avbSigningKey?.sha256 ?? '';
      this.render();
    });
    root.querySelector('[data-action="cancel-remove-avb-key"]')?.addEventListener('click', () => {
      this.removingAVBKey = '';
      this.render();
    });
    root.querySelector('[data-action="remove-avb-key"]')?.addEventListener('click', async () => {
      const sha = this.removingAVBKey;
      if (!sha || this.avbSigningKey?.sha256 !== sha) return;
      await this.busyOps.run('avb:remove-key', async () => {
        this.render();
        const removed = await Backend.removeAVBKey(sha);
        if (removed.error) {
          this.showError(removed.error);
          return;
        }
        if (this.storedAVBKeys.some((key) => key.sha256 === sha && key.path === this.avbSigningKey?.path)) {
          this.avbSigningKey = null;
        }
        this.storedAVBKeys = this.storedAVBKeys.filter((key) => key.sha256 !== sha);
        this.removingAVBKey = '';
        this.showNotice('已移除本地密钥副本。');
      });
      this.render();
    });
    root.querySelector('[data-action="clear-vbmeta-key"]')?.addEventListener('click', () => {
      this.removingAVBKey = '';
      this.avbSigningKey = null;
      this.render();
    });
    root.querySelector('[data-action="sign-vbmeta"]')?.addEventListener('click', async () => {
      if (!this.avbSignSource || !this.avbSigningKey || (this.avbSignMode !== 'vbmeta' && !this.avbSignPayload)) return;
      if (this.avbSignMode === 'update' && !this.avbSignPartition) return;
      const result =
        this.avbSignMode === 'update'
          ? this.chainAnchor
            ? await Backend.updateVBMetaChainKey(
                this.avbSignSource,
                this.avbSignPartition,
                this.avbSignPayload,
                this.chainAnchor.sha256,
                this.avbSigningKey,
                this.unpackOutputRoot,
              )
            : await Backend.updateVBMetaPartitionHash(
                this.avbSignSource,
                this.avbSignPartition,
                this.avbSignPayload,
                this.avbSigningKey,
                this.unpackOutputRoot,
              )
          : this.avbSignMode === 'footer'
            ? this.sparseFooter
              ? await Backend.signPartitionAVBSparseFooter(
                  this.avbSignSource,
                  this.avbSignPayload,
                  this.avbSigningKey,
                  this.unpackOutputRoot,
                )
              : await Backend.signPartitionAVBHashFooter(
                  this.avbSignSource,
                  this.avbSignPayload,
                  this.avbSigningKey,
                  this.unpackOutputRoot,
                )
            : this.avbSignFlags !== 'keep'
              ? await Backend.signStandaloneVBMetaWithFlags(
                  this.avbSignSource,
                  this.avbSigningKey,
                  Number(this.avbSignFlags),
                  this.unpackOutputRoot,
                )
              : await Backend.signStandaloneVBMeta(this.avbSignSource, this.avbSigningKey, this.unpackOutputRoot);
      if (result.error) this.showError(result.error);
    });
    root.querySelector('[data-action="audit-fastboot-hashes"]')?.addEventListener('click', async () => {
      const result = await Backend.auditFastbootHashes(
        this.fastbootPreviewId,
        this.unpackOutputRoot,
        this.avbTrustAnchor,
      );
      if (result.error) this.showError(result.error);
    });
    root.querySelector('[data-action="audit-fastboot-factory-checksums"]')?.addEventListener('click', async (event) => {
      const button = event.currentTarget as HTMLButtonElement;
      button.disabled = true;
      const result = await Backend.auditFastbootFactoryChecksums(this.fastbootPreviewId);
      if (result.error) {
        this.showError(result.error);
        button.disabled = false;
      }
    });
    root.querySelector('[data-action="pick-avb-trust-anchor"]')?.addEventListener('click', async () => {
      const result = await Backend.pickAVBTrustAnchor();
      if (result.error) return this.showError(result.error);
      if (!result.data) return;
      this.avbTrustAnchor = result.data;
      this.fastbootTrustResult = null;
      this.render();
    });
    root.querySelector('[data-action="clear-avb-trust-anchor"]')?.addEventListener('click', () => {
      this.avbTrustAnchor = null;
      this.fastbootTrustResult = null;
      this.render();
    });
    root.querySelector('[data-action="check-fastboot-trust"]')?.addEventListener('click', async () => {
      const anchor = this.avbTrustAnchor;
      if (!anchor) return;
      const previewId = this.fastbootPreviewId;
      const result = await Backend.checkFastbootTrust(previewId, anchor);
      if (result.error) return this.showError(result.error);
      if (!result.data || this.avbTrustAnchor !== anchor || this.fastbootPreviewId !== previewId) return;
      this.fastbootTrustResult = result.data;
      this.render();
    });
    root.querySelector('[data-action="pick-fastboot"]')?.addEventListener('click', async () => {
      const picked = await Backend.pickFastbootArchive();
      if (picked.error) return this.showError(picked.error);
      if (!picked.data) return;
      void Backend.recordRecentFile('archive', picked.data).then((rf) => {
        if (rf.ok && rf.data) this.recentFiles = rf.data;
      });
      const result = await Backend.previewFastboot(picked.data);
      if (result.error) return this.showError(result.error);
      if (result.data) this.activateFastbootPreview(picked.data, result.data);
    });
    const markAll = root.querySelector<HTMLInputElement>('[data-fastboot-mark-all]');
    const fastbootRows = Array.from(root.querySelectorAll<HTMLTableRowElement>('[data-fastboot-row]'));
    const marks = Array.from(root.querySelectorAll<HTMLInputElement>('[data-fastboot-mark]'));
    const importButton = root.querySelector<HTMLButtonElement>('[data-action="import-fastboot-project"]');
    const unpackSelectedBtn = root.querySelector<HTMLButtonElement>('[data-action="fastboot-unpack-selected"]');
    const markCount = root.querySelector<HTMLOutputElement>('[data-fastboot-mark-count]');
    const syncMarks = () => {
      const visibleMarks = marks.filter((m) => !m.closest<HTMLTableRowElement>('[data-fastboot-row]')?.hidden);
      const visibleCheckedCount = visibleMarks.filter((m) => this.fastbootMarks.has(m.dataset.fastbootMark!)).length;
      if (markAll) {
        markAll.checked = visibleMarks.length > 0 && visibleCheckedCount === visibleMarks.length;
        markAll.indeterminate = visibleCheckedCount > 0 && visibleCheckedCount < visibleMarks.length;
      }
      if (importButton)
        importButton.disabled =
          !this.fastbootMarks.size || this.fastbootImportSubmitting || importButton.dataset.importBusy === 'true';
      if (unpackSelectedBtn)
        unpackSelectedBtn.disabled =
          !this.fastbootMarks.size ||
          this.fastbootSmartUnpackSubmitting ||
          unpackSelectedBtn.dataset.unpackBusy === 'true';
      if (markCount) markCount.textContent = `${this.fastbootMarks.size} 个已勾选`;
    };
    if (markAll) {
      syncMarks();
      markAll.addEventListener('change', () => {
        const visibleMarks = marks.filter((m) => !m.closest<HTMLTableRowElement>('[data-fastboot-row]')?.hidden);
        for (const checkbox of visibleMarks) {
          checkbox.checked = markAll.checked;
          const member = checkbox.dataset.fastbootMark!;
          if (markAll.checked) this.fastbootMarks.add(member);
          else this.fastbootMarks.delete(member);
        }
        syncMarks();
      });
      for (const checkbox of marks) {
        checkbox.addEventListener('change', () => {
          const member = checkbox.dataset.fastbootMark!;
          if (checkbox.checked) this.fastbootMarks.add(member);
          else this.fastbootMarks.delete(member);
          syncMarks();
        });
      }
    }
    root.querySelector<HTMLInputElement>('[data-fastboot-penetrate-super]')?.addEventListener('change', (ev) => {
      this.fastbootPenetrateSuper = (ev.currentTarget as HTMLInputElement).checked;
    });
    root.querySelector('[data-action="fastboot-select-unpackable"]')?.addEventListener('click', () => {
      const preview = this.state?.tasks.find((t) => t.id === this.fastbootPreviewId)?.resultData as
        FastbootPreview | undefined;
      if (!preview) return;
      this.fastbootMarks.clear();
      for (const img of preview.images) {
        if (classifyFastbootMember(img).unpackable) {
          this.fastbootMarks.add(img.member);
        }
      }
      for (const checkbox of marks) {
        checkbox.checked = this.fastbootMarks.has(checkbox.dataset.fastbootMark!);
      }
      syncMarks();
    });
    const isCurrentFastbootConflicted = (): boolean => {
      const preview = this.state?.tasks.find((t) => t.id === this.fastbootPreviewId)?.resultData as
        FastbootPreview | undefined;
      if (!preview) return false;
      const baseName = preview.source.split(/[\\/]/).pop()?.toLowerCase();
      return Boolean(
        baseName && this.hashRows.some((r) => r.name.toLowerCase() === baseName && r.sha256 !== preview.sha256),
      );
    };
    unpackSelectedBtn?.addEventListener('click', async () => {
      if (
        isCurrentFastbootConflicted() ||
        this.fastbootSmartUnpackSubmitting ||
        !this.fastbootMarks.size ||
        !this.fastbootPreviewId
      )
        return;
      this.fastbootSmartUnpackSubmitting = true;
      unpackSelectedBtn.disabled = true;
      try {
        const outRoot = this.unpackOutputRoot || this.state?.settings.paths.projectsDir || '';
        const res = await Backend.unpackFastbootSelection(
          this.fastbootPreviewId,
          [...this.fastbootMarks],
          this.fastbootPenetrateSuper,
          outRoot,
        );
        if (res.error) this.showError(res.error);
        else
          this.showNotice(
            `已提交线刷包一键解包任务（${this.fastbootMarks.size} 项${this.fastbootPenetrateSuper ? '，含穿透 super' : ''}）`,
          );
      } finally {
        this.fastbootSmartUnpackSubmitting = false;
        this.render();
      }
    });
    root.querySelector('[data-action="fastboot-unpack-all"]')?.addEventListener('click', async () => {
      const preview = this.state?.tasks.find((t) => t.id === this.fastbootPreviewId)?.resultData as
        FastbootPreview | undefined;
      if (isCurrentFastbootConflicted() || this.fastbootSmartUnpackSubmitting || !preview || !this.fastbootPreviewId)
        return;
      const unpackableMembers = preview.images
        .filter((img) => classifyFastbootMember(img).unpackable)
        .map((img) => img.member);
      if (!unpackableMembers.length) {
        this.showNotice('当前线刷包未识别到可直接解包的分区或 Boot 镜像。');
        return;
      }
      this.fastbootSmartUnpackSubmitting = true;
      this.render();
      try {
        const outRoot = this.unpackOutputRoot || this.state?.settings.paths.projectsDir || '';
        const res = await Backend.unpackFastbootSelection(
          this.fastbootPreviewId,
          unpackableMembers,
          this.fastbootPenetrateSuper,
          outRoot,
        );
        if (res.error) this.showError(res.error);
        else this.showNotice(`已提交全包一键穿透解包任务（${unpackableMembers.length} 个核心镜像）`);
      } finally {
        this.fastbootSmartUnpackSubmitting = false;
        this.render();
      }
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-direct-unpack]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const member = btn.dataset.fastbootDirectUnpack!;
        if (isCurrentFastbootConflicted() || !this.fastbootPreviewId || !member) return;
        const outRoot = this.unpackOutputRoot || this.state?.settings.paths.projectsDir || '';
        const res = await Backend.unpackFastbootSelection(
          this.fastbootPreviewId,
          [member],
          this.fastbootPenetrateSuper,
          outRoot,
        );
        if (res.error) this.showError(res.error);
        else this.showNotice(`已提交直接解包任务：${member}`);
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-project-batch-unpack]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const projId = btn.dataset.fastbootProjectBatchUnpack!;
        if (!projId) return;
        const res = await Backend.unpackFastbootProjectBatch(projId, this.fastbootPenetrateSuper);
        if (res.error) this.showError(res.error);
        else this.showNotice('已提交线刷包工程一键批量解包任务（含穿透 super）');
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-smart-select-wt]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const wt = btn.dataset.smartSelectWt!;
        if (this.studioWorkTree !== wt) {
          this.repackOutName = '';
        }
        this.studioWorkTree = wt;
        this.studioWorkTreeManual = false;
        this.studioManualFilesystem = '';
        this.studioManualPartition = '';
        this.projectTab = 'partitions';
        this.highlightedAnchor = 'mod-unpack';
        this.render();
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-smart-jump-boot]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const dir = btn.dataset.smartJumpBoot!;
        this.selectedBootWorkDir = dir;
        this.syncBootWorkDirDraft(dir);
        this.bootStudioSubTab = 'boot';
        this.projectTab = 'partitions';
        this.highlightedAnchor = 'mod-boot-studio';
        this.render();
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-smart-jump-vboot]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const dir = btn.dataset.smartJumpVboot!;
        this.selectedVendorBootWorkDir = dir;
        this.syncVendorBootWorkDirDraft(dir);
        if (this.fstabRootDir !== dir) {
          this.fstabRootDir = dir;
          this.fstabFiles = [];
          this.selectedFstabRelPath = '';
          this.fstabLastPatch = null;
        }
        this.bootStudioSubTab = 'vendor_boot';
        this.projectTab = 'partitions';
        this.highlightedAnchor = 'mod-boot-studio';
        this.render();
      });
    });
    importButton?.addEventListener('click', async () => {
      if (this.fastbootImportSubmitting || !this.fastbootMarks.size) return;
      this.fastbootImportSubmitting = true;
      importButton.disabled = true;
      try {
        const result = await Backend.importFastbootProject(
          this.fastbootPreviewId,
          [...this.fastbootMarks],
          this.unpackOutputRoot,
        );
        if (result.error) this.showError(result.error);
      } finally {
        this.fastbootImportSubmitting = false;
        this.render();
      }
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-open-project]').forEach((button) => {
      button.addEventListener('click', async () => {
        const id = button.dataset.fastbootOpenProject!;
        const result = await Backend.openFastbootProject(id);
        if (result.error) return this.showError(result.error);
        if (result.data) {
          const opened = result.data;
          this.fastbootProject = opened;
          this.fastbootBaseline = null;
          this.render();
          const baseline = await Backend.getFastbootProjectBaseline(id);
          if (this.fastbootProject !== opened) return;
          if (baseline.error) return this.showError(baseline.error);
          if (baseline.data) {
            this.rememberFastbootBaseline(baseline.data);
            this.render();
          }
        }
      });
    });
    root.querySelector<HTMLButtonElement>('[data-fastboot-project-audit]')?.addEventListener('click', async (event) => {
      const current = this.fastbootProject;
      const button = event.currentTarget as HTMLButtonElement;
      if (
        !current?.sourceAvailable ||
        current.id !== button.dataset.fastbootProjectAudit ||
        this.fastbootAuditSubmitting
      )
        return;
      this.fastbootAuditSubmitting = true;
      button.disabled = true;
      try {
        const result = await Backend.runFastbootProjectAudit(current.id, this.avbTrustAnchor);
        if (result.error) this.showError(result.error);
      } finally {
        this.fastbootAuditSubmitting = false;
        this.render();
      }
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-restore-preview]').forEach((button) => {
      button.addEventListener('click', async () => {
        const project = this.fastbootProject;
        if (!project || project.id !== button.dataset.fastbootRestorePreview) return;
        const result = await Backend.previewFastbootProject(project.id);
        if (result.error) return this.showError(result.error);
        if (result.data && this.fastbootProject === project) {
          this.activateFastbootPreview(
            project.source,
            result.data,
            project.images.map((entry) => entry.image.member),
          );
        }
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-project-unpack]').forEach((button) => {
      button.addEventListener('click', async () => {
        const result = await Backend.unpackPartition(button.dataset.fastbootProjectUnpack!, button.dataset.projectDir!);
        if (result.error) this.showError(result.error);
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-extract]').forEach((button) => {
      button.addEventListener('click', async () => {
        if (isCurrentFastbootConflicted()) return;
        const result = await Backend.extractFastbootImage(
          this.fastbootPreviewId,
          button.dataset.fastbootExtract!,
          this.unpackOutputRoot,
        );
        if (result.error) this.showError(result.error);
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-pick-replacement]').forEach((button) => {
      button.addEventListener('click', async () => {
        const previewId = this.fastbootPreviewId;
        let source = button.dataset.builtImage;
        if (!source) {
          const picked = await Backend.pickImageToolFile(false);
          if (picked.error) return this.showError(picked.error);
          source = picked.data;
        }
        if (!source || previewId !== this.fastbootPreviewId) return;
        this.fastbootReplacements.set(button.dataset.fastbootPickReplacement!, source);
        this.render();
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-fastboot-remove-replacement]').forEach((button) => {
      button.addEventListener('click', () => {
        this.fastbootReplacements.delete(button.dataset.fastbootRemoveReplacement!);
        this.render();
      });
    });
    root.querySelector<HTMLSelectElement>('[data-fastboot-export-format]')?.addEventListener('change', (event) => {
      const value = (event.currentTarget as HTMLSelectElement).value;
      if (value === 'fastboot_tgz' || value === 'fastboot_script') {
        this.fastbootExportFormat = value;
        this.render();
      }
    });
    root.querySelector('[data-action="repack-fastboot"]')?.addEventListener('click', async () => {
      await this.busyOps.run('fastboot:repack', async () => {
        const replacements = Array.from(this.fastbootReplacements, ([member, source]) => ({ member, source }));
        const exportFormat = this.effectiveFastbootExportFormat();
        this.render();
        const result =
          exportFormat === 'fastboot_script'
            ? await Backend.exportFastbootScriptPackage(
                this.fastbootPreviewId,
                replacements,
                this.unpackOutputRoot,
                this.avbTrustAnchor,
              )
            : await Backend.repackFastboot(
                this.fastbootPreviewId,
                replacements,
                this.unpackOutputRoot,
                this.avbTrustAnchor,
              );
        if (result.error) this.showError(result.error);
      });
      this.render();
    });
    root.querySelector<HTMLInputElement>('[data-browse-filter]')?.addEventListener('input', (ev) => {
      const el = ev.currentTarget as HTMLInputElement;
      const start = el.selectionStart ?? el.value.length;
      const end = el.selectionEnd ?? el.value.length;
      this.browseFilter = el.value;
      if (this.imeComposing) return;
      this.render();
      const inp = document.querySelector<HTMLInputElement>('[data-browse-filter]');
      if (inp) {
        inp.focus();
        inp.setSelectionRange(start, end);
      }
    });
    root.querySelector<HTMLInputElement>('[data-fastboot-filter]')?.addEventListener('input', (ev) => {
      this.fastbootImageFilter = (ev.currentTarget as HTMLInputElement).value;
      const q = this.fastbootImageFilter.trim().toLowerCase();
      for (const row of fastbootRows) {
        const m = row.dataset.member || '';
        const n = row.dataset.name || '';
        row.hidden = Boolean(q && !m.includes(q) && !n.includes(q));
      }
      syncMarks();
    });
    root.querySelector<HTMLSelectElement>('[data-avb-quick-payload]')?.addEventListener('change', (ev) => {
      const val = (ev.currentTarget as HTMLSelectElement).value;
      if (!val) return;
      this.avbSignPayload = val;
      this.render();
    });
    root.querySelectorAll<HTMLButtonElement>('[data-use-partition-image]').forEach((button) => {
      button.addEventListener('click', async () => {
        const image = button.dataset.usePartitionImage!;
        if (button.dataset.imageType === 'super') {
          const result = await Backend.previewSuper(image, 0);
          if (result.error) return this.showError(result.error);
          this.clearSuperSelectionState();
          this.superSource = image;
          this.superSlot = '0';
          this.superPreviewId = result.data ?? '';
          this.projectTab = 'partitions';
          this.highlightedAnchor = 'mod-super';
          this.render();
          requestAnimationFrame(() =>
            document.getElementById('mod-super')?.scrollIntoView({ behavior: 'smooth', block: 'start' }),
          );
        } else {
          const result = await Backend.unpackPartition(image, this.unpackOutputRoot);
          if (result.error) return this.showError(result.error);
          this.projectTab = 'partitions';
          this.highlightedAnchor = 'mod-unpack';
          this.showNotice(`已跳转至分区工作台并提交解包：${image.split(/[\\/]/).pop()}`);
        }
      });
    });
    root.querySelector('[data-action="pick-super"]')?.addEventListener('click', async () => {
      const picked = await Backend.pickImageToolFile(false);
      if (picked.error) return this.showError(picked.error);
      if (!picked.data) return;
      void Backend.recordRecentFile('image', picked.data).then((rf) => {
        if (rf.ok && rf.data) this.recentFiles = rf.data;
      });
      this.clearSuperSelectionState();
      this.superSource = picked.data;
      this.superSlot = '0';
      this.superPreviewId = '';
      this.render();
    });
    const superSlotInput = root.querySelector<HTMLInputElement>('[data-super-slot]');
    superSlotInput?.addEventListener('input', (event) => {
      const nextSlot = (event.currentTarget as HTMLInputElement).value;
      if (nextSlot !== this.superSlot) {
        this.superSlot = nextSlot;
        this.clearSuperSelectionState();
      }
    });
    superSlotInput?.addEventListener('change', () => {
      this.render();
    });
    root.querySelector('[data-action="preview-super"]')?.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (!this.superSource) return;
      const result = await Backend.previewSuper(this.superSource, Number(this.superSlot));
      if (result.error) return this.showError(result.error);
      this.clearSuperSelectionState();
      this.superPreviewId = result.data ?? '';
      this.render();
    });
    root.querySelectorAll<HTMLButtonElement>('[data-super-extract]').forEach((button) => {
      button.addEventListener('click', async () => {
        const result = await Backend.extractSuperPartition(this.superPreviewId, button.dataset.superExtract!);
        if (result.error) this.showError(result.error);
      });
    });
    root.querySelector('[data-action="repack-super"]')?.addEventListener('click', async () => {
      this.render();
      const result = await Backend.repackSuper(this.superPreviewId);
      if (result.error) this.showError(result.error);
    });
    root.querySelectorAll<HTMLButtonElement>('[data-repack-partition]').forEach((button) => {
      button.addEventListener('click', async () => {
        const isErofs = button.dataset.filesystem === 'erofs';
        let dir = button.dataset.repackPartition ?? '';
        if (!dir) {
          const picked = await Backend.pickDirectoryDialog(
            `选择工程 work 下的 ${isErofs ? 'EROFS' : 'ext4'} 解包分区`,
            this.state?.settings.paths.projectsDir ?? '',
          );
          if (picked.error) return this.showError(picked.error);
          if (!picked.data) return;
          dir = picked.data;
        }
        const task = await (isErofs ? Backend.repackErofs(dir) : Backend.repackExt4(dir));
        if (task.error) this.showError(task.error);
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-result-dir]').forEach((button) => {
      button.addEventListener('click', async () => {
        const opened = await Backend.openExistingDirectory(button.dataset.resultDir!);
        if (opened.error) this.showError(opened.error);
      });
    });

    root.querySelectorAll<HTMLInputElement>('[data-hash-key]').forEach((input) =>
      input.addEventListener('input', () => {
        this.hashDraft[input.dataset.hashKey!] = input.value;
      }),
    );
    const hashFile = root.querySelector<HTMLInputElement>('[data-hash-file]');
    hashFile?.addEventListener('change', async () => {
      const file = hashFile.files?.[0];
      if (!file) return;
      if (file.size > 2097152) {
        this.showNotice('文件超过 2 MiB。');
        hashFile.value = '';
        return;
      }
      try {
        await this.updateHashes('merge', await file.text());
      } catch {
        this.showNotice('读取文件失败。');
      }
      this.render();
    });
    root.querySelectorAll<HTMLButtonElement>('[data-hash-op]').forEach((button) =>
      button.addEventListener('click', async () => {
        const op = button.dataset.hashOp!;
        if (op === 'load') {
          hashFile?.click();
          return;
        }
        if (op === 'fill') {
          const p = this.state?.tasks.find((t) => t.id === this.fastbootPreviewId)?.resultData as
            FastbootPreview | undefined;
          if (p)
            this.hashDraft = {
              name: p.source.split(/[\\/]/).pop() ?? '',
              sha256: p.sha256,
              source: '本机预览，未独立验证',
            };
        } else if (op === 'save') await this.updateHashes('merge', JSON.stringify([this.hashDraft]));
        else if (op === 'reload') await this.updateHashes();
        else if (op === 'export') {
          if (this.hashRows.length === 0) {
            this.showNotice('当前本地固件哈希库为空，暂无可导出记录。');
            return;
          }
          const dest = await Backend.pickDirectoryDialog('导出固件哈希库到目录', '');
          if (dest.error) return this.showError(dest.error);
          if (!dest.data) return;
          const result = await Backend.exportFirmwareHashes(dest.data);
          if (result.error) return this.showError(result.error);
          if (result.data) this.showNotice('已导出到 ' + result.data);
        } else if (op === 'prev') this.hashPage = Math.max(0, this.hashPage - 1);
        else if (op === 'next')
          this.hashPage = Math.min(Math.max(0, Math.ceil(this.hashRows.length / 10) - 1), this.hashPage + 1);
        else {
          const name = this.hashRows[Number(op)]?.name;
          if (!name) return;
          if (this.hashDelete === name) await this.updateHashes('delete', name);
          else this.hashDelete = name;
        }
        this.render();
      }),
    );

    root.querySelector<HTMLSelectElement>('[data-compare-mode]')?.addEventListener('change', (ev) => {
      this.compareMode = (ev.currentTarget as HTMLSelectElement).value === 'directory' ? 'directory' : 'archive';
      this.comparePaths = ['', ''];
      this.compareId = '';
      this.compareInspectPath = '';
      this.compareInspectDiff = null;
      this.compareSelectedPaths.clear();
      this.compareExportResult = null;
      this.render();
    });
    root.querySelectorAll<HTMLButtonElement>('[data-compare-pick]').forEach((button) => {
      button.addEventListener('click', async () => {
        const index = Number(button.dataset.comparePick);
        const paths = this.comparePaths;
        const picked =
          this.compareMode === 'directory'
            ? await Backend.pickDirectoryDialog(
                index ? '选择对照目录' : '选择基准目录',
                paths[index] || this.unpackOutputRoot,
              )
            : await Backend.pickCompareArchive();
        if (picked.error) return this.showError(picked.error);
        if (!picked.data || paths !== this.comparePaths) return;
        paths[index] = picked.data;
        this.compareId = '';
        this.compareInspectPath = '';
        this.compareInspectDiff = null;
        this.compareSelectedPaths.clear();
        this.compareExportResult = null;
        this.render();
      });
    });
    root.querySelector('[data-compare-swap]')?.addEventListener('click', () => {
      this.comparePaths.reverse();
      this.compareId = '';
      this.compareInspectPath = '';
      this.compareInspectDiff = null;
      this.compareSelectedPaths.clear();
      this.compareExportResult = null;
      this.render();
    });
    root.querySelector('[data-compare-run]')?.addEventListener('click', async () => {
      if (this.comparePending || !this.comparePaths.every(Boolean)) return;
      this.comparePending = true;
      this.compareId = '';
      this.compareInspectPath = '';
      this.compareInspectDiff = null;
      this.compareSelectedPaths.clear();
      this.compareExportResult = null;
      this.compareCategoryFilter = 'all';
      this.compareStatusFilter = 'all';
      this.compareKeyword = '';
      this.render();
      try {
        const queued = await Backend.compareFirmware(this.compareMode, this.comparePaths[0], this.comparePaths[1]);
        if (queued.error) return this.showError(queued.error);
        this.compareId = queued.data ?? '';
      } finally {
        this.comparePending = false;
        this.render();
      }
    });
    root.querySelectorAll<HTMLButtonElement>('[data-compare-cat]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.compareCategoryFilter = btn.dataset.compareCat || 'all';
        this.render();
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-compare-status]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.compareStatusFilter = (btn.dataset.compareStatus || 'all') as typeof this.compareStatusFilter;
        this.render();
      });
    });
    root.querySelector<HTMLInputElement>('[data-compare-filter-kw]')?.addEventListener('input', (ev) => {
      if (this.imeComposing) return;
      const el = ev.currentTarget as HTMLInputElement;
      const start = el.selectionStart ?? el.value.length;
      const end = el.selectionEnd ?? el.value.length;
      this.compareKeyword = el.value;
      this.render();
      const next = document.querySelector<HTMLInputElement>('[data-compare-filter-kw]');
      if (next) {
        next.focus();
        next.setSelectionRange(start, end);
      }
    });
    root.querySelectorAll<HTMLButtonElement>('[data-compare-inspect-path]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const relPath = btn.dataset.compareInspectPath || '';
        if (!relPath || !this.comparePaths.every(Boolean) || this.compareInspectLoading) return;
        const seq = ++this.compareInspectSeq;
        const snapMode = this.compareMode;
        const snapLeft = this.comparePaths[0];
        const snapRight = this.comparePaths[1];
        this.compareInspectPath = relPath;
        this.compareInspectLoading = true;
        this.compareInspectDiff = null;
        this.render();
        try {
          const res = await Backend.inspectCompareFileDiff(snapMode, snapLeft, snapRight, relPath);
          if (
            seq !== this.compareInspectSeq ||
            this.compareMode !== snapMode ||
            this.comparePaths[0] !== snapLeft ||
            this.comparePaths[1] !== snapRight ||
            this.compareInspectPath !== relPath
          ) {
            return;
          }
          if (res.error) return this.showError(res.error);
          this.compareInspectDiff = res.data ?? null;
        } finally {
          if (seq === this.compareInspectSeq) {
            this.compareInspectLoading = false;
            this.render();
            requestAnimationFrame(() => {
              document.querySelector('.of-diff-viewer-panel')?.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
            });
          }
        }
      });
    });
    root.querySelector('[data-compare-inspect-copy]')?.addEventListener('click', async () => {
      const d = this.compareInspectDiff;
      if (!d) return;
      const lines: string[] = [`# Diff: ${d.path}`, d.summary];
      if (d.propChanges?.length) {
        for (const pc of d.propChanges) {
          lines.push(`[${pc.status}] ${pc.key}: ${pc.before ?? '(none)'} -> ${pc.after ?? '(none)'}`);
        }
      }
      if (d.lines?.length) {
        for (const ln of d.lines) {
          const pfx = ln.op === 'add' ? '+' : ln.op === 'del' ? '-' : ln.op === 'hunk' ? '' : ' ';
          lines.push(`${pfx}${ln.text}`);
        }
      }
      try {
        await navigator.clipboard.writeText(lines.join('\n'));
        this.showNotice(`已复制 ${d.path} 的精确差异到剪贴板。`);
      } catch {
        this.showNotice('无法自动写入剪贴板，请手动选中文本复制。');
      }
    });
    root.querySelector('[data-compare-inspect-close]')?.addEventListener('click', () => {
      this.compareInspectPath = '';
      this.compareInspectDiff = null;
      this.render();
    });

    // Projects Sub-Tab & Instant Feature Finder actions (Batch 76)
    root.querySelectorAll<HTMLButtonElement>('[data-project-tab]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const nextTab = btn.dataset.projectTab as ProjectSubTab | undefined;
        if (!nextTab) return;
        if (this.projectTab === 'overview' && nextTab !== 'overview' && this.showProjectAudit) {
          this.auditLogViewer.unmount();
        }
        this.projectTab = nextTab;
        this.featureSearchQuery = '';
        this.featureSearchActiveIdx = 0;
        this.highlightedAnchor = '';
        this.render();
        const body = document.querySelector<HTMLElement>('[data-role="zone-body"]');
        if (body) body.scrollTop = 0;
      });
    });
    const bindFeatureJump = (scope: ParentNode): void => {
      scope.querySelectorAll<HTMLButtonElement>('[data-feature-jump]').forEach((btn) => {
        btn.addEventListener('click', () => {
          if (btn.dataset.featureJump) {
            this.jumpToFeatureById(btn.dataset.featureJump);
          }
        });
      });
    };
    const refreshSearchDropdowns = (): void => {
      const html = this.renderQuickSearchResultsHtml();
      root.querySelectorAll<HTMLElement>('[data-role="quick-search-results"]').forEach((host) => {
        host.innerHTML = html;
        bindFeatureJump(host);
      });
    };
    root.querySelectorAll<HTMLInputElement>('[data-action="feature-search"]').forEach((searchInput) => {
      searchInput.addEventListener('input', () => {
        this.featureSearchQuery = searchInput.value;
        this.featureSearchActiveIdx = 0;
        root.querySelectorAll<HTMLInputElement>('[data-action="feature-search"]').forEach((other) => {
          if (other !== searchInput) other.value = searchInput.value;
        });
        refreshSearchDropdowns();
      });
      searchInput.addEventListener('keydown', (ev) => {
        const matches = this.getQuickSearchMatches();
        if (ev.key === 'ArrowDown') {
          if (!matches.length) return;
          ev.preventDefault();
          this.featureSearchActiveIdx = (this.featureSearchActiveIdx + 1) % matches.length;
          refreshSearchDropdowns();
        } else if (ev.key === 'ArrowUp') {
          if (!matches.length) return;
          ev.preventDefault();
          this.featureSearchActiveIdx = (this.featureSearchActiveIdx - 1 + matches.length) % matches.length;
          refreshSearchDropdowns();
        } else if (ev.key === 'Enter') {
          if (!this.featureSearchQuery.trim()) return;
          ev.preventDefault();
          if (matches.length) {
            const idx = Math.max(0, Math.min(this.featureSearchActiveIdx, matches.length - 1));
            this.jumpToFeatureById(matches[idx].id);
          }
        }
      });
    });
    bindFeatureJump(root);
    root.querySelectorAll<HTMLButtonElement>('[data-toc-scroll]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const id = btn.dataset.tocScroll;
        if (!id) return;
        const el = document.getElementById(id);
        if (!el) return;
        el.scrollIntoView({ behavior: 'smooth', block: 'start' });
        el.classList.add('of-mod-highlight');
        window.setTimeout(() => el.classList.remove('of-mod-highlight'), 1500);
      });
    });

    // Delegated domain event binders (modularized in Batch 78)
    bindPartitionsStudioEvents(this, root);
    bindProjectsEditEvents(this, root);
    bindForceADBEvents(this, root);
    bindAPKToolsEvents(this, root);
    bindProjectsWorkbenchEvents(this, root);
    bindDeviceLogEvents(this, root);
    bindPortingEvents(this, root);
    bindSchemesEvents(this, root);
    bindSettingsEvents(this, root);

    // Centralized [data-open-path] handler (prevents duplicate openDirectory + openExistingDirectory triggers).
    root.querySelectorAll<HTMLButtonElement>('[data-open-path]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const raw = (btn.dataset.openPath || '').trim();
        if (!raw) return;
        if (btn.dataset.openPathCreate === '1') {
          const res = await Backend.openDirectory(raw);
          if (!res.ok && res.error) this.showError(res.error);
          return;
        }
        // Open parent folder when output path is an archive/image file (.zip / .img / .tgz / .json / .txt).
        const isFile = /\.(zip|img|raw|tgz|tar\.gz|json|txt|apk|bin)$/i.test(raw);
        const targetDir = isFile ? raw.replace(/[\\/][^\\/]+$/, '') : raw;
        const res = await Backend.openExistingDirectory(targetDir || raw);
        if (!res.ok && res.error) this.showError(res.error);
      });
    });

    // D1/D2/D3: Pre-Flash Health Audit, AVB Partition Size Guard, Batch vbmeta Chain Sign
    root.querySelector('[data-action="preflight-run-audit"]')?.addEventListener('click', async () => {
      const wt = this.getActiveEditWorkTree() || '';
      const board = this.getActivePortingBoard();
      const recentImgs: string[] = [];
      for (const t of this.state?.tasks ?? []) {
        if (t.status !== 'succeeded' || !t.resultData) continue;
        if (t.kind === 'ext4_repack' || t.kind === 'ext4_layout') {
          const p = (t.resultData as Ext4RepackResult).imagePath;
          if (p) recentImgs.push(p);
        } else if (t.kind === 'erofs_repack') {
          const p = (t.resultData as ErofsRepackResult).outcome?.imagePath;
          if (p) recentImgs.push(p);
        }
        if (recentImgs.length >= 6) break;
      }
      const res = await Backend.runPreFlashHealthAudit({
        workTreeDir: wt || undefined,
        imagePaths: recentImgs.length ? recentImgs : undefined,
        superBudgetBytes: board?.superBudgetBytes || undefined,
        superUsedBytes: board?.superUsedBytes || undefined,
        fstabDir: this.fstabRootDir || this.vendorBootWorkDirs[0]?.workDir || undefined,
        targetFs: this.repackTargetFS !== 'keep' ? this.repackTargetFS : undefined,
        erofsCompressor: this.erofsCompressor || undefined,
      });
      if (res.error) return this.showError(res.error);
      this.preFlashAuditReport = res.data ?? null;
      if (res.data) this.showNotice(res.data.summary);
      this.render();
    });
    root.querySelector('[data-action="avb-check-size-guard"]')?.addEventListener('click', async () => {
      if (!this.avbSignSource || !this.avbSignPayload) return;
      const res = await Backend.checkAVBPartitionSizeGuard(this.avbSignSource, this.avbSignPayload);
      if (res.error) return this.showError(res.error);
      this.avbSizeGuardResult = res.data ?? null;
      if (res.data) this.showNotice(res.data.summary);
      this.render();
    });
    root.querySelector('[data-action="avb-batch-add"]')?.addEventListener('click', async () => {
      const picked = await Backend.pickImageToolFile(false);
      if (picked.error) return this.showError(picked.error);
      if (!picked.data) return;
      const base = (picked.data.split(/[\\/]/).pop() || 'boot.img').replace(/\.(img|raw|bin)$/i, '');
      this.avbBatchQueue.push({ partition: base, replacementPath: picked.data });
      this.render();
    });
    root.querySelectorAll<HTMLInputElement>('[data-avb-batch-part]').forEach((inp) => {
      inp.addEventListener('input', () => {
        const idx = Number(inp.dataset.avbBatchPart);
        if (this.avbBatchQueue[idx]) this.avbBatchQueue[idx].partition = inp.value.trim();
      });
    });
    root.querySelectorAll<HTMLButtonElement>('[data-avb-batch-rm]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const idx = Number(btn.dataset.avbBatchRm);
        if (idx >= 0 && idx < this.avbBatchQueue.length) {
          this.avbBatchQueue.splice(idx, 1);
          this.render();
        }
      });
    });
    root.querySelector('[data-action="avb-batch-run"]')?.addEventListener('click', async () => {
      if (!this.avbSignSource || !this.avbSigningKey || !this.avbBatchQueue.length) return;
      await this.busyOps.run('avb:batch-sign', async () => {
        const outRoot = this.unpackOutputRoot || this.state?.settings.paths.projectsDir || '';
        const res = await Backend.runBatchAVBChainSign(
          this.avbSignSource,
          this.avbBatchQueue,
          this.avbSigningKey!.path,
          this.avbSigningKey!.sha256,
          outRoot,
        );
        if (res.error) this.showError(res.error);
        else this.showNotice(`已提交 vbmeta 多分区批量链式重签任务（${this.avbBatchQueue.length} 个分区）`);
      });
    });

    root.querySelector('[data-action="cancel-diag-export"]')?.addEventListener('click', () => {
      if (this.diagExporting) return;
      this.diagExportPreview = null;
      this.diagExportFilter = null;
      this.render();
    });

    root.querySelector('[data-action="cancel-update-apply"]')?.addEventListener('click', () => {
      if (this.updateApplying) return;
      this.showUpdateApplyConfirm = false;
      this.render();
    });

    root.querySelector('[data-action="confirm-update-apply"]')?.addEventListener('click', async () => {
      if (this.updateApplying) return;
      if (!(await this.flushBeforeExit('立即退出并更新'))) return;
      this.updateApplying = true;
      this.render();
      const res = await Backend.applyStagedUpdate();
      if (!res.ok) {
        this.updateApplying = false;
        this.showUpdateApplyConfirm = false;
        if (res.error) this.showError(res.error);
        this.render();
        return;
      }
      this.showNotice('已启动原地更新程序，OmniForge 即将自动退出并在替换完成后重新启动。');
      this.render();
    });

    root.querySelector('[data-action="confirm-diag-export"]')?.addEventListener('click', async () => {
      if (this.diagExporting || !this.diagExportFilter) return;
      const filter = this.diagExportFilter;
      this.diagExporting = true;
      this.render();
      try {
        const res = await Backend.exportDiagnosticBundleDialog(filter);
        this.diagExporting = false;
        this.diagExportPreview = null;
        this.diagExportFilter = null;
        this.render();
        if (!res.ok && res.error) {
          this.showError(res.error);
          return;
        }
        if (res.data) {
          this.showNotice(`诊断包 (.zip) 已导出至：${res.data}`);
        }
      } catch (err) {
        this.diagExporting = false;
        this.diagExportPreview = null;
        this.diagExportFilter = null;
        this.render();
        this.showError({ code: 'OF-9002', userMessage: err instanceof Error ? err.message : '导出诊断包失败。' });
      }
    });

    root.querySelectorAll<HTMLElement>('.md3-dialog-backdrop').forEach((backdrop) => {
      backdrop.addEventListener('mousedown', (ev) => {
        if (ev.target !== backdrop) return;
        if (this.pendingCmdConfirmModal) {
          this.pendingCmdConfirmModal = null;
          this.showNotice('已取消执行包含外部命令（run_command）的方案。');
          this.render();
        } else if (this.portingPresetsOpen) {
          this.portingPresetsOpen = false;
          this.render();
        } else if (this.feedbackDraft.open && !this.feedbackDraft.submitting) {
          this.closeFeedbackModal();
        } else if (this.onboardingState.open && !this.onboardingState.saving) {
          void this.completeOnboarding(true);
        } else if (this.newVersionPromptOpen) {
          this.newVersionPromptOpen = false;
          this.render();
        } else if (this.closePrompt) {
          this.closePrompt = null;
          this.closePromptRemember = false;
          this.render();
        } else if (this.showUpdateApplyConfirm && !this.updateApplying) {
          this.showUpdateApplyConfirm = false;
          this.render();
        } else if (this.diagExportPreview && !this.diagExporting) {
          this.diagExportPreview = null;
          this.diagExportFilter = null;
          this.render();
        } else if (this.showFactoryConfirm && !this.factoryResetting) {
          this.showFactoryConfirm = false;
          this.factoryConfirmText = '';
          this.render();
        } else if (this.showResetConfirm) {
          this.showResetConfirm = false;
          this.render();
        } else if (this.droppedAnalysis) {
          this.droppedAnalysis = null;
          this.render();
        }
      });
    });

    root.querySelector('[data-action="open-feedback"]')?.addEventListener('click', () => {
      void this.openFeedbackModal('bug', 'github');
    });

    root.querySelector('[data-action="open-onboarding"]')?.addEventListener('click', () => {
      this.openOnboardingModal(0);
    });

    // New Version Prompt Dialog events
    root.querySelectorAll('[data-action="dismiss-update-prompt"]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.newVersionPromptOpen = false;
        this.render();
      });
    });

    root.querySelector('[data-action="skip-update-version"]')?.addEventListener('click', async () => {
      const latest = this.updateCheck?.latestVersion || '';
      this.newVersionPromptOpen = false;
      if (latest) {
        await this.saveSettings((d) => {
          d.updates = { ...(d.updates ?? { checkOnStartup: true }), skippedVersion: latest };
        });
        this.showNotice(`已跳过 v${latest} 的自动弹窗提醒（您仍可在「设置 → 检查更新」手动更新）。`);
      }
      this.render();
    });

    root.querySelector('[data-action="prompt-download-update"]')?.addEventListener('click', () => {
      this.newVersionPromptOpen = false;
      void this.jumpToFeatureById('updates');
      void this.downloadStagedUpdate();
    });

    root.querySelector('[data-action="prompt-apply-update"]')?.addEventListener('click', () => {
      this.newVersionPromptOpen = false;
      if (this.stagedUpdate) {
        this.showUpdateApplyConfirm = true;
      }
      this.render();
    });

    // Feedback Modal events
    root.querySelectorAll('[data-feedback-action="close"]').forEach((btn) => {
      btn.addEventListener('click', () => {
        if (this.feedbackDraft.submitting) return;
        this.closeFeedbackModal();
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-feedback-kind]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.feedbackDraft.kind = btn.dataset.feedbackKind === 'suggestion' ? 'suggestion' : 'bug';
        this.feedbackDraft.errorMsg = '';
        this.render();
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-feedback-group]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const grp = btn.dataset.feedbackGroup === 'email' ? 'email' : 'github';
        this.feedbackDraft.targetGroup = grp;
        this.feedbackDraft.channel = grp === 'email' ? 'email_client' : 'github';
        this.feedbackDraft.errorMsg = '';
        this.render();
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-feedback-channel]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const ch = btn.dataset.feedbackChannel as FeedbackDraftState['channel'];
        if (ch) {
          this.feedbackDraft.channel = ch;
          this.feedbackDraft.errorMsg = '';
          this.render();
        }
      });
    });

    root.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-feedback-field]').forEach((el) => {
      const field = el.dataset.feedbackField!;
      const evtName = el instanceof HTMLInputElement && el.type === 'checkbox' ? 'change' : 'input';
      el.addEventListener(evtName, () => {
        if (field === 'includeAllLogs' && el instanceof HTMLInputElement) {
          this.feedbackDraft.includeAllLogs = el.checked;
          saveIncludeLogsPref(el.checked);
          if (!el.checked) this.feedbackDraft.uploadGist = false;
          this.render();
        } else if (field === 'uploadGist' && el instanceof HTMLInputElement) {
          this.feedbackDraft.uploadGist = el.checked;
          this.render();
        } else if (field === 'smtpUseTls' && el instanceof HTMLInputElement) {
          this.feedbackDraft.smtpUseTls = el.checked;
        } else if (field === 'title') {
          this.feedbackDraft.title = el.value;
        } else if (field === 'description') {
          this.feedbackDraft.description = el.value;
        } else if (field === 'stepsToReproduce') {
          this.feedbackDraft.stepsToReproduce = el.value;
        } else if (field === 'contact') {
          this.feedbackDraft.contact = el.value;
        } else if (field === 'githubToken') {
          this.feedbackDraft.githubToken = el.value;
        } else if (field === 'smtpHost') {
          this.feedbackDraft.smtpHost = el.value;
        } else if (field === 'smtpPort') {
          this.feedbackDraft.smtpPort = el.value;
        } else if (field === 'smtpUsername') {
          this.feedbackDraft.smtpUsername = el.value;
        } else if (field === 'smtpPassword') {
          this.feedbackDraft.smtpPassword = el.value;
        }
      });
    });

    root.querySelector('[data-feedback-action="submit"]')?.addEventListener('click', () => {
      void this.submitFeedbackModal();
    });

    root.querySelector('[data-feedback-action="reveal-bundle"]')?.addEventListener('click', async () => {
      const zipPath = this.feedbackDraft.result?.bundleZipPath;
      if (!zipPath) return;
      const res = await Backend.revealFileInExplorer(zipPath);
      if (!res.ok && res.error) this.showError(res.error);
    });

    root.querySelector('[data-feedback-action="copy-report"]')?.addEventListener('click', () => {
      const text = this.feedbackDraft.result?.clipboardText;
      if (!text) return;
      if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        void navigator.clipboard.writeText(text).then(() => {
          this.showNotice('已复制完整反馈与脱敏日志摘要到剪贴板。');
        });
      }
    });

    root.querySelectorAll<HTMLButtonElement>('[data-feedback-open-url]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const u = btn.dataset.feedbackOpenUrl;
        if (!u) return;
        const res = await Backend.openExternalURL(u);
        if (!res.ok && res.error) this.showError(res.error);
      });
    });

    // First-Run Onboarding Guide Modal events
    root.querySelectorAll('[data-onboarding-action="skip"]').forEach((btn) => {
      btn.addEventListener('click', () => {
        void this.completeOnboarding(true);
      });
    });

    root.querySelector('[data-onboarding-action="prev"]')?.addEventListener('click', () => {
      this.onboardingState.stepIndex = Math.max(0, this.onboardingState.stepIndex - 1);
      this.render();
    });

    root.querySelector('[data-onboarding-action="next"]')?.addEventListener('click', () => {
      this.onboardingState.stepIndex = Math.min(ONBOARDING_STEPS.length - 1, this.onboardingState.stepIndex + 1);
      this.render();
    });

    root.querySelector('[data-onboarding-action="finish"]')?.addEventListener('click', () => {
      void this.completeOnboarding(false);
    });

    root.querySelectorAll<HTMLButtonElement>('[data-onboarding-goto]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const idx = Number(btn.dataset.onboardingGoto);
        if (Number.isFinite(idx)) {
          this.onboardingState.stepIndex = Math.max(0, Math.min(ONBOARDING_STEPS.length - 1, idx));
          this.render();
        }
      });
    });

    root.querySelectorAll<HTMLInputElement>('[data-onboarding-pref]').forEach((chk) => {
      chk.addEventListener('change', () => {
        if (chk.dataset.onboardingPref === 'checkOnStartup') {
          this.onboardingState.checkOnStartup = chk.checked;
        } else if (chk.dataset.onboardingPref === 'autoPromptOnNewVersion') {
          this.onboardingState.autoPromptOnNewVersion = chk.checked;
        }
      });
    });

    root.querySelectorAll<HTMLButtonElement>('[data-onboarding-jump-zone]').forEach((btn) => {
      btn.addEventListener('click', async () => {
        const zone = btn.dataset.onboardingJumpZone as NavZone;
        const tab = btn.dataset.onboardingJumpTab as ProjectSubTab | '';
        await this.completeOnboarding(true);
        if (zone) {
          await this.switchZone(zone);
          if (zone === 'projects' && tab) {
            this.projectTab = tab;
            this.render();
          }
        }
      });
    });

    root.querySelector('[data-action="quick-hide-tray"]')?.addEventListener('click', async () => {
      const res = await Backend.hideToTray();
      if (!res.ok && res.error) this.showError(res.error);
    });

    root.querySelector<HTMLInputElement>('[data-role="close-prompt-remember"]')?.addEventListener('change', (ev) => {
      this.closePromptRemember = (ev.currentTarget as HTMLInputElement).checked;
    });

    root.querySelector('[data-action="close-prompt-cancel"]')?.addEventListener('click', () => {
      this.closePrompt = null;
      this.closePromptRemember = false;
      this.render();
    });

    root.querySelector('[data-action="close-prompt-hide"]')?.addEventListener('click', async () => {
      const remember = this.closePromptRemember && this.closePrompt?.reason === 'close_ask';
      this.closePrompt = null;
      this.closePromptRemember = false;
      this.render();
      if (remember) {
        await this.saveSettings((d) => {
          d.behavior = {
            closeAction: 'minimize_to_tray',
            confirmExitWhenBusy: d.behavior?.confirmExitWhenBusy ?? true,
            notifyOnBackgroundTask: d.behavior?.notifyOnBackgroundTask ?? true,
            showMinimizeTip: d.behavior?.showMinimizeTip ?? true,
          };
        });
      }
      const res = await Backend.hideToTray();
      if (!res.ok && res.error) this.showError(res.error);
    });

    root.querySelector('[data-action="close-prompt-exit"]')?.addEventListener('click', async () => {
      if (!(await this.flushBeforeExit('完全退出程序'))) return;
      const remember = this.closePromptRemember && this.closePrompt?.reason === 'close_ask';
      this.closePrompt = null;
      this.closePromptRemember = false;
      this.render();
      if (remember) {
        await this.saveSettings((d) => {
          d.behavior = {
            closeAction: 'exit',
            confirmExitWhenBusy: d.behavior?.confirmExitWhenBusy ?? true,
            notifyOnBackgroundTask: d.behavior?.notifyOnBackgroundTask ?? true,
            showMinimizeTip: d.behavior?.showMinimizeTip ?? true,
          };
        });
      }
      const res = await Backend.quitApp(true);
      if (!res.ok && res.error) this.showError(res.error);
    });

    root.querySelector('[data-action="ask-reset"]')?.addEventListener('click', () => {
      this.showResetConfirm = true;
      this.render();
    });

    root.querySelector('[data-action="cancel-reset"]')?.addEventListener('click', () => {
      this.showResetConfirm = false;
      this.render();
    });

    root.querySelector('[data-action="confirm-reset"]')?.addEventListener('click', async () => {
      await this.busyOps.run('settings:reset', async () => {
        this.showResetConfirm = false;
        this.demoSchemeEnabled = false;
        this.demoProjectEnabled = false;
        const res = await Backend.resetSettings();
        if (!res.ok || !res.data) {
          if (res.error) this.showError(res.error);
          return;
        }
        this.state = res.data;
        this.nameTemplateDraft = res.data.settings.paths.outputNameTemplate;
        this.templatePreviewText = '';
        this.reapplyTheme();
        this.showNotice('已恢复全局默认设置。');
      });
    });

    root.querySelector('[data-action="ask-factory-reset"]')?.addEventListener('click', () => {
      this.factoryError = '';
      this.factoryConfirmText = '';
      this.showFactoryConfirm = true;
      this.render();
      document.getElementById('factory-confirmation')?.focus();
    });
    root.querySelector('[data-action="cancel-factory-reset"]')?.addEventListener('click', () => {
      this.showFactoryConfirm = false;
      this.factoryConfirmText = '';
      this.render();
    });
    const factoryForm = root.querySelector<HTMLFormElement>('[data-action="factory-reset"]');
    const confirmation = factoryForm?.querySelector<HTMLInputElement>('[name="confirmation"]');
    const submit = factoryForm?.querySelector<HTMLButtonElement>('[type="submit"]');
    confirmation?.addEventListener('input', () => {
      this.factoryConfirmText = confirmation.value;
      if (submit) submit.disabled = confirmation.value !== '恢复出厂设置';
    });
    factoryForm?.addEventListener('submit', async (event) => {
      event.preventDefault();
      if (this.factoryResetting || confirmation?.value !== '恢复出厂设置') return;
      this.factoryResetting = true;
      this.factoryError = '';
      this.render();
      try {
        const res = await Backend.factoryReset(confirmation.value);
        if (!res.ok || !res.data) {
          this.factoryError = res.error?.userMessage ?? '恢复出厂设置未完成。';
          return;
        }
        this.showFactoryConfirm = false;
        this.factoryConfirmText = '';
        this.stagedUpdate = null;
        this.showUpdateApplyConfirm = false;
        this.dataCleanupSummary = null;
        this.startupNotice = null;
        this.portingBoards = [];
        this.portingSync.resetAll();
        this.portingActiveBoardId = '';
        this.portingSelectedCardId = '';
        this.portingAddPickerCol = null;
        this.portingConfirmDeleteId = '';
        this.portingUndoStack = [];
        this.portingRedoStack = [];
        this.state = res.data;
        this.nameTemplateDraft = res.data.settings.paths.outputNameTemplate;
        this.demoSchemeEnabled = false;
        this.demoProjectEnabled = false;
        this.deletingSchemeId = '';
        this.deletingWorkspacePath = '';
        this.debloatScanId = '';
        this.debloatWorkTree = '';
        this.debloatFilter = '';
        this.debloatRiskFilter = 'all';
        this.fastbootImageFilter = '';
        this.browseFilter = '';
        this.propForceSwitch = false;
        this.debloatMode = 'module';
        this.debloatSelected.clear();
        this.debloatRemoveConfirmed = false;
        this.debloatLastChecklist = null;
        this.debloatPresets = [];
        this.selectedDebloatPresetId = '';
        this.debloatPresetNameDraft = '';
        this.propEditor.resetCustomPresets();
        this.recipes = [];
        this.selectedRecipeId = '';
        this.recipeDraftName = '';
        this.recipeDraftDesc = '';
        this.recipeDraftWorkTree = '';
        this.recipeDraftPropFile = 'build.prop';
        this.recipeDraftPropKey = '';
        this.recipeDraftPropVal = '';
        this.recipeDraftPropDelete = false;
        this.recipeDraftPropRules = [];
        this.recipeIncludeDebloat = true;
        this.recipeReplayTarget = '';
        this.recipeCompat = null;
        this.recipeConfirmRemove = false;
        this.deletingRecipeId = '';
        this.partitionWorkTrees = [];
        this.studioWorkTree = '';
        this.studioWorkTreeManual = false;
        this.studioManualFilesystem = '';
        this.studioManualPartition = '';
        this.studioQuickInspect = null;
        this.repackSparseMode = 'keep';
        this.ext4SizeMode = 'keep';
        this.ext4AutoMarginMiB = 32;
        this.ext4CustomSizeMiB = 512;
        this.erofsCompressor = '';
        this.erofsPCluster = 0;
        this.repackOutName = '';
        this.superSelectedExtract.clear();
        this.superMultiReplacements.clear();
        this.superSparseMode = 'keep';
        this.superAllowResize = false;
        this.bootWorkDirs = [];
        this.selectedBootWorkDir = '';
        this.bootRepackCmdline = '';
        this.bootRepackClearCmdline = false;
        this.bootRepackRamdiskFmt = 'keep';
        this.bootRepackPadOriginal = true;
        this.droppedAnalysis = null;
        this.repackTargetFS = 'keep';
        this.f2fsInspect = null;
        this.bootStudioSubTab = 'boot';
        this.vendorBootInspect = null;
        this.vendorBootWorkDirs = [];
        this.selectedVendorBootWorkDir = '';
        this.vendorBootCmdline = '';
        this.vendorBootClearCmdline = false;
        this.vendorBootConfig = '';
        this.vendorBootUseConfig = false;
        this.vendorBootRamdiskFmt = 'keep';
        this.vendorBootPadOriginal = true;
        this.fstabRootDir = '';
        this.fstabFiles = [];
        this.selectedFstabRelPath = '';
        this.fstabDisableAVB = true;
        this.fstabDisableEnc = false;
        this.fstabConvertFs = 'none';
        this.fstabTargetMounts = '';
        this.fstabLastPatch = null;
        this.payloadMode = 'local';
        this.payloadRemoteUrl = '';
        this.payloadRemoteProbing = false;
        this.payloadRemoteInspect = null;
        this.payloadRemoteSelectedParts.clear();
        this.sdatSourceMode = 'files';
        this.sdatTransferPath = '';
        this.sdatDataPath = '';
        this.sdatTransferInfo = null;
        this.sdatZipPath = '';
        this.sdatZipPartitions = [];
        this.sdatZipPartition = '';
        this.sdatZipSelectedParts.clear();
        this.sdatBrotliPath = '';
        try {
          window.localStorage.removeItem('of_sdat_brotli_path');
        } catch {
          /* ignore */
        }
        this.imgToSdatInputPath = '';
        this.imgToSdatPartition = '';
        this.imgToSdatBrotli = false;
        this.sysModWorkTree = '';
        this.sysModDiff = null;
        this.sysModSelectedFiles.clear();
        this.sysModSelectedProps.clear();
        this.sysModCustomProps = [];
        this.sysModNewPropKey = '';
        this.sysModNewPropVal = '';
        this.sysModReplaceText = '';
        this.adbPkgAuditLoading = false;
        this.adbPkgAuditReport = null;
        this.adbPkgSelectedPaths.clear();
        this.adbPkgKeyword = '';
        this.batchRemoveScope = '';
        this.batchReplayTargets.clear();
        this.batchExtraTargets = [];
        this.selectedPluginId = '';
        this.pluginTaskType = 'inspect';
        this.pluginInputPath = '';
        this.pluginParamsJson = '';
        this.rootBootPath = '';
        this.rootBootInfo = null;
        this.rootPayloadPath = '';
        this.rootAuxLKMPath = '';
        this.rootKPToolsPath = '';
        this.rootSuperKey = '';
        this.semanticWorkTree = '';
        this.semanticScan = null;
        this.semanticGAppsZip = '';
        this.semanticGAppsInfo = null;
        this.semanticOdexSelected.clear();
        this.semanticNotice = '';
        this.payloadInputPath = '';
        this.payloadInspect = null;
        this.payloadSelectedParts.clear();
        this.payloadXZToolPath = '';
        this.payloadStructInputs = [];
        this.devDevices = [];
        this.devSelectedSerial = '';
        this.devInfo = null;
        this.devPropFilter = '';
        this.devAnalysis = null;
        this.devLogStatus = { capturing: false, totalLines: 0, droppedLines: 0, crashCount: 0 };
        this.devDictFilter = '';
        this.devDictCategory = 'all';
        this.devDictBusy = false;
        this.devDictNewKw = '';
        this.devDictNewTrans = '';
        this.devTransTestInput = '';
        this.devTransTestOutput = '';
        this.deviceLogViewer.setEntries([]);
        this.taskCheckpoints = [];
        this.showProjectAudit = false;
        this.projectTab = 'overview';
        this.featureSearchQuery = '';
        this.featureSearchActiveIdx = 0;
        this.highlightedAnchor = '';
        this.auditLogViewer.unmount();
        this.auditLogViewer.setEntries([]);
        this.comparePaths = ['', ''];
        this.compareMode = 'archive';
        this.compareId = '';
        this.romLookupInput = '';
        this.romLookupResult = null;
        this.templatePreviewText = '';
        this.selectedSchemeId = '';
        this.schemeDraftYaml = '';
        this.schemeDraftDoc = null;
        this.schemeStepParamDrafts = {};
        this.schemeValidationNotice = '';
        this.schemeValidationError = '';
        this.schemeDryRunReport = null;
        this.schemeMatchResult = null;
        this.schemeRunInputPath = '';
        this.schemeRunModel = '';
        this.schemeRunVersion = '';
        this.schemeRunPartitions = '';
        this.browseId = '';
        this.browseLast = undefined;
        this.hashDraft = {};
        this.hashDelete = '';
        await this.updateHashes();
        const [, , , , dictResp, logsResp] = await Promise.all([
          this.reloadSchemes(undefined, true),
          this.reloadDebloatPresets(false),
          this.refreshWorkspaceStorage(false),
          this.reloadPlugins(false),
          Backend.getLogDictionary(),
          Backend.queryAppLogs({ minLevel: 'DEBUG', tag: '', keyword: '', useRegex: false, afterId: 0, limit: 5000 }),
          this.reloadDataCleanup(false),
        ]);
        if (dictResp.ok && dictResp.data) {
          this.devDict = dictResp.data;
        }
        if (logsResp.ok && logsResp.data) {
          this.appLogViewer.setEntries(logsResp.data);
        }
        this.unpackOutputRoot = '';
        this.compositeSelection = { scanId: '', indices: new Set<number>() };
        this.fastbootSource = '';
        this.fastbootPreviewId = '';
        this.fastbootMarks.clear();
        this.fastbootProjects = [];
        this.fastbootProject = null;
        this.fastbootBaseline = null;
        this.avbTrustAnchor = null;
        this.avbSignSource = '';
        this.avbSignPayload = '';
        this.sparseFooter = false;
        this.avbSignMode = 'vbmeta';
        this.avbSignFlags = 'keep';
        this.avbSignPreviewId = '';
        this.chainAnchor = null;
        this.avbSignPartition = '';
        this.avbSigningKey = null;
        this.storedAVBKeys = [];
        this.removingAVBKey = '';
        this.fastbootTrustResult = null;
        this.fastbootReplacements.clear();
        this.fastbootExportFormat = null;
        this.tarTool = '';
        this.superSource = '';
        this.superSlot = '0';
        this.superPreviewId = '';
        this.compareSelectedPaths.clear();
        this.compareExportResult = null;
        this.dtboInspect = null;
        this.externalDiffReport = null;
        this.superFitResult = null;
        this.bootModulesReport = null;
        this.debloatDepsReport = null;
        this.sysModTreePreview = null;
        this.bootAnimSources = [];
        this.bootAnimResult = null;
        this.debugCleanReport = null;
        this.preFlashAuditReport = null;
        this.avbSizeGuardResult = null;
        this.avbBatchQueue = [];
        this.savedWirelessADB = [];
        this.portingSnapshotBarOpen = false;
        this.portingSnapshots = [];
        this.portingELFReport = null;
        this.droppedFileRecommendation = null;
        this.recentFiles = [];
        this.forceADBResult = null;
        this.devSELinuxExtract = null;
        this.devForceADBDiag = null;
        this.resetSELinuxEnforcingState();
        this.resetPortingBoardProState();
        this.propChainRoot = '';
        this.propChainReport = null;
        this.propChainAlignPreview = null;
        this.propChainManualText = '';
        this.sharedBlocksRepairResult = null;
        this.erofsAlgoReport = null;
        this.fstabConsistencyReport = null;
        this.vendorBootBudget = null;
        this.flashTemplateBundle = null;
        this.approvedRunCommandPairs.clear();
        this.pendingCmdConfirmModal = null;
        this.propEditor = new PropEditor();
        this.reapplyTheme();
        this.showNotice('已恢复出厂设置。');
      } catch (err) {
        this.factoryError = err instanceof Error ? err.message : '恢复出厂设置未完成。';
      } finally {
        this.factoryResetting = false;
        this.render();
      }
    });

    // Global Drag-and-Drop Smart Modal events
    root.querySelectorAll<HTMLButtonElement>('[data-action="dismiss-drop-modal"]').forEach((btn) => {
      btn.addEventListener('click', () => {
        this.droppedAnalysis = null;
        this.render();
      });
    });
    root.querySelector<HTMLElement>('[data-drop-backdrop]')?.addEventListener('click', (ev) => {
      if (ev.target === ev.currentTarget) {
        this.droppedAnalysis = null;
        this.render();
      }
    });
    root.querySelectorAll<HTMLButtonElement>('[data-drop-action]').forEach((btn) => {
      btn.addEventListener('click', () => {
        const actId = btn.dataset.dropAction!;
        void this.handleDroppedAction(actId);
      });
    });

    this.bindFooterEvents(root);
    bindCompatPreflightEvents(this, root);
    bindPropOverrideChainEvents(this, root);
  }
}

window.addEventListener('DOMContentLoaded', () => {
  const app = new OmniForgeApp();
  void app.init();
});
