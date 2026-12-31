import type { ApiResponse, PortingBoard, PublicError } from './types/models';

export interface PortingSaveCoordinatorHost {
  getBoards: () => PortingBoard[];
  setBoards: (boards: PortingBoard[]) => void;
  getActiveBoardId: () => string;
  saveToBackend: (board: PortingBoard) => Promise<ApiResponse<PortingBoard>>;
  onSaveError: (board: PortingBoard | null, error?: PublicError, notify?: boolean) => void;
  onSaveSuccess: (board: PortingBoard, notify: boolean) => void;
  scheduleAutoSave: (boardId: string) => void;
  cancelAutoSaveTimer: (boardId?: string) => void;
}

interface PendingSaveEntry {
  notify: boolean;
  waiters: Array<{ targetSeq: number; waitUntilClean: boolean; resolve: (ok: boolean) => void }>;
}

// Merge independent edits against the last acknowledged version. Treat
// ordinary arrays as indivisible, but match board cards by ID, not position.
const conflict = Symbol('conflicting board edits');

function isRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

function mergeValue(base: unknown, draft: unknown, incoming: unknown): unknown {
  const original = JSON.stringify(base);
  const local = JSON.stringify(draft);
  if (local === original) return incoming;
  const remote = JSON.stringify(incoming);
  if (remote === original || remote === local) return draft;
  if (!isRecord(base) || !isRecord(draft) || !isRecord(incoming)) return conflict;
  const fields = new Map<string, unknown>();
  for (const key of new Set([...Object.keys(base), ...Object.keys(draft), ...Object.keys(incoming)])) {
    const value = mergeValue(
      Object.hasOwn(base, key) ? base[key] : undefined,
      Object.hasOwn(draft, key) ? draft[key] : undefined,
      Object.hasOwn(incoming, key) ? incoming[key] : undefined,
    );
    if (value === conflict) return conflict;
    if (value !== undefined) fields.set(key, value);
  }
  return Object.fromEntries(fields);
}

function mergeBoard(base: PortingBoard, draft: PortingBoard, incoming: PortingBoard): PortingBoard | null {
  if (
    base.id !== draft.id ||
    base.id !== incoming.id ||
    (base.generation && (draft.generation !== base.generation || incoming.generation !== base.generation))
  )
    return null;
  const split = ({ cards, ...fields }: PortingBoard) => ({
    fields,
    order: cards.map((card) => card.id),
    byId: Object.fromEntries(cards.map((card) => [card.id, card])),
  });
  const result = mergeValue(split(base), split(draft), split(incoming));
  if (result === conflict) return null;
  const { fields, order, byId } = result as ReturnType<typeof split>;
  return { ...fields, cards: order.map((id) => byId[id]) };
}

/**
 * Serialized, per-board dirty/version-aware save & sync coordinator for PortingBoard.
 * - Guarantees at most ONE backend save in flight at any time (4.1).
 * - Tracks dirty state & mutation sequence per board so inactive dirty boards and
 *   recently saved boards are never rolled back by slow list responses (4.3).
 * - Returns Promise<boolean> receipts so leave-board / import / delete flows can block
 *   safely on save failures without clearing dirty (4.2, 4.4).
 */
export class PortingSaveCoordinator {
  public readonly dirtyBoardIds = new Set<string>();
  private readonly mutationSeqByBoard = new Map<string, number>();
  private readonly lastSavedVersionByBoard = new Map<string, number>();
  private readonly deletedBoardTombstones = new Map<string, number>();
  private globalSyncVersion = 0;

  private readonly pendingByBoard = new Map<string, PendingSaveEntry>();
  private inFlightBoardId = '';
  private drainPromise: Promise<void> | null = null;
  private readonly acknowledged = new Map<string, PortingBoard>();
  private host: PortingSaveCoordinatorHost;

  constructor(host: PortingSaveCoordinatorHost) {
    this.host = host;
    for (const board of host.getBoards()) this.remember(board);
  }

  private remember(board: PortingBoard): void {
    if (board.revision !== undefined) this.acknowledged.set(board.id, structuredClone(board));
  }

  // Replay just the original edit. A saved revision, a newly generated
  // result or an unrelated edit made after the snapshot must survive.
  public applyHistory(active: PortingBoard, from: PortingBoard, to: PortingBoard): PortingBoard | null {
    const merged = mergeBoard(from, to, active);
    if (!merged) this.reportConflict(active);
    return merged ? structuredClone(merged) : null;
  }

  public get isSaving(): boolean {
    return this.inFlightBoardId !== '' || this.drainPromise !== null;
  }

  public get savingBoardId(): string {
    return this.inFlightBoardId;
  }

  public get currentSyncVersion(): number {
    return this.globalSyncVersion;
  }

  public getBoardSeq(boardId: string): number {
    return this.mutationSeqByBoard.get(boardId) ?? 0;
  }

  public isBoardDirty(boardId: string): boolean {
    if (!boardId) return false;
    return this.dirtyBoardIds.has(boardId);
  }

  public hasAnyDirty(): boolean {
    return this.dirtyBoardIds.size > 0;
  }

  public isActiveDirty(): boolean {
    return this.isBoardDirty(this.host.getActiveBoardId());
  }

  public isBoardBusyOrDirty(boardId: string): boolean {
    if (!boardId) return false;
    return this.dirtyBoardIds.has(boardId) || this.inFlightBoardId === boardId || this.pendingByBoard.has(boardId);
  }

  public markDirty(boardId: string): number {
    if (!boardId) return 0;
    const nextSeq = (this.mutationSeqByBoard.get(boardId) ?? 0) + 1;
    this.mutationSeqByBoard.set(boardId, nextSeq);
    this.dirtyBoardIds.add(boardId);
    this.globalSyncVersion++;
    return nextSeq;
  }

  public markSynced(boardId: string): void {
    if (!boardId) return;
    const board = this.host.getBoards().find((item) => item.id === boardId);
    if (board) this.remember(board);
    this.dirtyBoardIds.delete(boardId);
    this.globalSyncVersion++;
    this.lastSavedVersionByBoard.set(boardId, this.globalSyncVersion);
  }

  public isDeleted(boardId: string): boolean {
    if (!boardId) return false;
    return this.deletedBoardTombstones.has(boardId);
  }

  public markDeleted(boardId: string): void {
    if (!boardId) return;
    this.clearBoard(boardId);
    this.globalSyncVersion++;
    this.deletedBoardTombstones.set(boardId, this.globalSyncVersion);
  }

  public clearBoard(boardId: string): void {
    if (!boardId) return;
    this.host.cancelAutoSaveTimer(boardId);
    this.dirtyBoardIds.delete(boardId);
    this.mutationSeqByBoard.delete(boardId);
    this.acknowledged.delete(boardId);
    this.lastSavedVersionByBoard.delete(boardId);
    const pending = this.pendingByBoard.get(boardId);
    if (pending) {
      this.pendingByBoard.delete(boardId);
      for (const w of pending.waiters) w.resolve(false);
    }
  }

  public resetAll(): void {
    this.host.cancelAutoSaveTimer();
    this.dirtyBoardIds.clear();
    this.mutationSeqByBoard.clear();
    this.acknowledged.clear();
    this.lastSavedVersionByBoard.clear();
    this.deletedBoardTombstones.clear();
    this.globalSyncVersion = 0;
    for (const [, pending] of this.pendingByBoard) {
      for (const w of pending.waiters) w.resolve(false);
    }
    this.pendingByBoard.clear();
  }

  public beginListFetch(): number {
    return this.globalSyncVersion;
  }

  /**
   * Merges a listPortingBoards() response without clobbering any dirty board (active or inactive)
   * and without rolling back any board whose local save/push completed after the list fetch started.
   */
  public applyListResponse(startedVersion: number, remoteBoards: PortingBoard[], force = false): PortingBoard[] {
    const localBoards = this.host.getBoards();
    const localById = new Map<string, PortingBoard>();
    for (const b of localBoards) localById.set(b.id, b);

    const keepLocalIds = new Set<string>();
    for (const b of localBoards) {
      const isDirty = this.isBoardBusyOrDirty(b.id);
      const savedAfterStart = (this.lastSavedVersionByBoard.get(b.id) ?? 0) > startedVersion;
      if ((!force && isDirty) || savedAfterStart) {
        keepLocalIds.add(b.id);
      }
    }

    const merged: PortingBoard[] = [];
    const seen = new Set<string>();
    for (const rb of remoteBoards) {
      if (this.deletedBoardTombstones.has(rb.id)) {
        continue;
      }
      seen.add(rb.id);
      if (keepLocalIds.has(rb.id) && localById.has(rb.id)) {
        merged.push(localById.get(rb.id)!);
      } else {
        this.remember(rb);
        merged.push(rb);
      }
    }
    // Preserve local dirty/recently-saved boards not yet present in stale list response.
    for (const lb of localBoards) {
      if (this.deletedBoardTombstones.has(lb.id)) {
        continue;
      }
      if (!seen.has(lb.id) && keepLocalIds.has(lb.id)) {
        merged.unshift(lb);
      }
    }
    this.host.setBoards(merged);
    return merged;
  }

  private reportConflict(local: PortingBoard): void {
    this.host.cancelAutoSaveTimer(local.id);
    this.host.onSaveError(
      local,
      { code: 'OF-STALE', userMessage: '看板有未同步或冲突的修改。已保留草稿，请核对并重新加载。' },
      true,
    );
  }

  private mergeRevision(local: PortingBoard, remote: PortingBoard): boolean {
    if (remote.revision === undefined) return false;
    if (remote.revision <= (local.revision ?? 0)) return false;
    const base = this.acknowledged.get(local.id);
    const merged =
      base && base.revision === local.revision && remote.revision === (base.revision ?? 0) + 1
        ? mergeBoard(base, local, remote)
        : null;
    if (!merged) {
      this.reportConflict(local);
      return false;
    }
    this.remember(remote);
    // Keep the editor's board reference, including for an import in flight.
    for (const key of Object.keys(local) as (keyof PortingBoard)[]) {
      if (!Object.hasOwn(merged, key)) delete local[key];
    }
    Object.assign(local, merged);
    return true;
  }

  /** Reconcile runner pushes and RPC responses without discarding unsaved edits. */
  public applyPushUpdate(updatedBoard: PortingBoard): void {
    if (!updatedBoard?.id || this.deletedBoardTombstones.has(updatedBoard.id)) return;
    const boards = this.host.getBoards();
    const idx = boards.findIndex((b) => b.id === updatedBoard.id);
    const local = boards[idx];
    if (local && (updatedBoard.revision ?? 0) < (local.revision ?? 0)) return;
    if (local?.generation && updatedBoard.generation !== local.generation) {
      this.reportConflict(local);
      return;
    }
    if (this.isBoardBusyOrDirty(updatedBoard.id)) {
      if (!local) return;
      if (updatedBoard.revision !== undefined) {
        if (!this.mergeRevision(local, updatedBoard)) return;
      } else {
        // Unversioned events cannot safely advance the draft's base.
        local.runState = updatedBoard.runState;
        for (const remoteCard of updatedBoard.cards) {
          const lc = local.cards.find((c) => c.id === remoteCard.id);
          if (lc) {
            lc.status = remoteCard.status;
            if (remoteCard.lastRun) lc.lastRun = remoteCard.lastRun;
            if (remoteCard.snapshotId) lc.snapshotId = remoteCard.snapshotId;
          }
        }
      }
      this.markDirty(local.id);
      this.host.scheduleAutoSave(local.id);
      return;
    }
    this.remember(updatedBoard);
    if (idx >= 0) boards[idx] = updatedBoard;
    else boards.unshift(updatedBoard);
    this.globalSyncVersion++;
    this.lastSavedVersionByBoard.set(updatedBoard.id, this.globalSyncVersion);
  }

  /**
   * Merges newly imported single card(s) returned by backend into the local board without
   * overwriting local edits on other cards.
   */
  public mergeImportedSingleCard(targetBoardId: string, serverBoard: PortingBoard, seqBeforeImport: number): number {
    if (this.deletedBoardTombstones.has(targetBoardId) || this.deletedBoardTombstones.has(serverBoard.id)) {
      return 0;
    }
    const boards = this.host.getBoards();
    const idx = boards.findIndex((b) => b.id === targetBoardId);
    if (idx < 0) {
      boards.unshift(serverBoard);
      this.markSynced(serverBoard.id);
      return serverBoard.cards.length;
    }
    const local = boards[idx];
    const existingIds = new Set(local.cards.map((c) => c.id));
    const added = serverBoard.cards.filter((c) => !existingIds.has(c.id));
    if (serverBoard.revision !== undefined) {
      if (!this.mergeRevision(local, serverBoard)) return 0;
    } else if (added.length > 0) {
      local.cards = [...local.cards, ...added];
    }
    const editedDuringImport = this.getBoardSeq(targetBoardId) !== seqBeforeImport || this.isBoardDirty(targetBoardId);
    if (editedDuringImport) {
      this.markDirty(targetBoardId);
      this.host.scheduleAutoSave(targetBoardId);
    } else {
      this.markSynced(targetBoardId);
    }
    return added.length;
  }

  /**
   * Queues a strictly serialized save for `boardId`.
   * Resolves `true` only after a backend save covering at least the board's current `mutationSeq`
   * succeeds, or `false` if the board is missing/deleted or the save fails (preserving dirty state).
   */
  public saveBoard(boardId: string, notify = false, waitUntilClean = false): Promise<boolean> {
    if (!boardId) {
      this.host.onSaveError(null, { code: 'OF-NOTFOUND', userMessage: '未指定目标移植看板，保存未执行。' }, notify);
      return Promise.resolve(false);
    }
    const exists = this.host.getBoards().some((b) => b.id === boardId);
    if (!exists) {
      this.host.onSaveError(
        null,
        { code: 'OF-NOTFOUND', userMessage: '目标移植看板不存在或已被删除，保存未执行。' },
        true,
      );
      return Promise.resolve(false);
    }
    // Only cancel the auto-save timer for THIS board, never other dirty boards!
    this.host.cancelAutoSaveTimer(boardId);

    const targetSeq = this.getBoardSeq(boardId);
    if (!this.isBoardBusyOrDirty(boardId) && !notify) {
      return Promise.resolve(true);
    }

    return new Promise<boolean>((resolve) => {
      let entry = this.pendingByBoard.get(boardId);
      if (!entry) {
        entry = { notify, waiters: [] };
        this.pendingByBoard.set(boardId, entry);
      } else if (notify) {
        entry.notify = true;
      }
      entry.waiters.push({ targetSeq, waitUntilClean, resolve });
      this.ensureDrainLoop();
    });
  }

  /**
   * Flushes all dirty boards (active and inactive) sequentially through the single-flight queue.
   */
  public async saveAllDirtyBoards(waitUntilClean = true): Promise<boolean> {
    const ids = Array.from(this.dirtyBoardIds);
    if (ids.length === 0) return true;
    let allOk = true;
    for (const id of ids) {
      if (!this.host.getBoards().some((b) => b.id === id)) {
        this.dirtyBoardIds.delete(id);
        continue;
      }
      const ok = await this.saveBoard(id, false, waitUntilClean);
      if (!ok) allOk = false;
    }
    return allOk;
  }

  private ensureDrainLoop(): void {
    if (this.drainPromise) return;
    this.drainPromise = (async () => {
      try {
        while (this.pendingByBoard.size > 0) {
          const next = this.pendingByBoard.entries().next();
          if (next.done) break;
          const [boardId, pending] = next.value;
          this.pendingByBoard.delete(boardId);
          await this.executeSingleSave(boardId, pending);
        }
      } finally {
        this.inFlightBoardId = '';
        this.drainPromise = null;
        if (this.pendingByBoard.size > 0) {
          this.ensureDrainLoop();
        }
      }
    })();
  }

  private async executeSingleSave(boardId: string, pending: PendingSaveEntry): Promise<void> {
    const current = this.host.getBoards().find((b) => b.id === boardId);
    if (!current) {
      // Board was removed while save was queued: never report false-positive success.
      this.dirtyBoardIds.delete(boardId);
      this.host.onSaveError(
        null,
        { code: 'OF-NOTFOUND', userMessage: '目标移植看板在排队保存期间已被删除，未保存。' },
        true,
      );
      for (const w of pending.waiters) w.resolve(false);
      return;
    }
    this.inFlightBoardId = boardId;
    const seqAtStart = this.getBoardSeq(boardId);
    // Snapshot to avoid mutating the payload mid-serialization while user keeps editing.
    const payload: PortingBoard = JSON.parse(JSON.stringify(current));
    let res: ApiResponse<PortingBoard>;
    try {
      res = await this.host.saveToBackend(payload);
    } catch (err) {
      res = {
        ok: false,
        data: undefined as unknown as PortingBoard,
        error: {
          code: 'OF-SAVE',
          userMessage: err instanceof Error ? err.message : '保存移植看板失败。',
        },
      };
    } finally {
      this.inFlightBoardId = '';
    }

    // If the board was deleted or resetAll() ran while saveToBackend was in flight,
    // never re-dirty, re-queue, or emit stale errors for a removed board.
    if (this.deletedBoardTombstones.has(boardId) || !this.host.getBoards().some((b) => b.id === boardId)) {
      this.dirtyBoardIds.delete(boardId);
      for (const w of pending.waiters) w.resolve(false);
      return;
    }

    if (!res.ok || !res.data) {
      // Preserve dirty flag on failure and report false to all waiters for this attempt.
      this.dirtyBoardIds.add(boardId);
      this.host.onSaveError(current, res.error, pending.notify);
      for (const w of pending.waiters) w.resolve(false);
      return;
    }

    const previous = this.acknowledged.get(boardId);
    if ((res.data.revision ?? 0) >= (previous?.revision ?? 0)) this.remember(res.data);
    const latestSeq = this.getBoardSeq(boardId);
    this.globalSyncVersion++;
    this.lastSavedVersionByBoard.set(boardId, this.globalSyncVersion);

    if (latestSeq === seqAtStart) {
      const boards = this.host.getBoards();
      const idx = boards.findIndex((b) => b.id === res.data!.id);
      if (idx >= 0) boards[idx] = res.data;
      this.dirtyBoardIds.delete(boardId);
      this.host.onSaveSuccess(res.data, pending.notify);
      for (const w of pending.waiters) w.resolve(true);
      return;
    }

    // The next queued payload must build on the acknowledged revision, even
    // when the editor already contains changes newer than the response.
    const edited = this.host.getBoards().find((b) => b.id === boardId);
    if (edited && (res.data.revision ?? 0) > (edited.revision ?? 0)) {
      edited.revision = res.data.revision;
      edited.generation = res.data.generation;
      edited.updatedAt = res.data.updatedAt;
    }

    // Board was edited while the save was in flight: keep dirty, resolve only non-waitUntilClean
    // waiters whose targetSeq <= seqAtStart, and re-queue remaining waiters (plus latest state) for immediate follow-up save!
    this.dirtyBoardIds.add(boardId);
    const remainingWaiters: Array<{ targetSeq: number; waitUntilClean: boolean; resolve: (ok: boolean) => void }> = [];
    for (const w of pending.waiters) {
      if (!w.waitUntilClean && w.targetSeq <= seqAtStart) {
        w.resolve(true);
      } else {
        remainingWaiters.push(w);
      }
    }
    let nextEntry = this.pendingByBoard.get(boardId);
    if (!nextEntry) {
      nextEntry = { notify: pending.notify, waiters: remainingWaiters };
      this.pendingByBoard.set(boardId, nextEntry);
    } else {
      if (pending.notify) nextEntry.notify = true;
      nextEntry.waiters.push(...remainingWaiters);
    }
  }
}

/**
 * App-level exclusive operation guard (survives full DOM re-renders unlike bind-closure booleans).
 */
export class ExclusiveOpGuard {
  private readonly activeKeys = new Set<string>();

  public isBusy(key: string): boolean {
    return this.activeKeys.has(key);
  }

  public async run<T>(key: string, fn: () => Promise<T>): Promise<{ executed: boolean; value?: T }> {
    if (this.activeKeys.has(key)) {
      return { executed: false };
    }
    this.activeKeys.add(key);
    try {
      const value = await fn();
      return { executed: true, value };
    } finally {
      this.activeKeys.delete(key);
    }
  }
}
