/**
 * frontend/src/modules/file-copy/useFileTransfer.ts
 *
 * Runs one copy at a time for the Copy Files browser: names it, starts it,
 * follows the backend's progress events, and cancels it when asked or when the
 * browser goes away.
 */

import { backend } from '@core/backend-api/models';
import { onEvent } from '@core/desktop-runtime';
import { errorHandler } from '@utils/errorHandler';
import { statusError } from '@utils/errorStatus';
import { useCallback, useEffect, useRef, useState } from 'react';
import { CancelFileTransfer, StartFileTransfer } from '@/core/backend-api';
import type { CopyDirection } from './fileCopyModel';

type ProgressEvent = backend.FileTransferProgressEvent;

/** What a copy is moving, for the progress and result lines. */
export interface TransferSubject {
  direction: CopyDirection;
  /** The entries being copied. */
  names: string[];
  /** The folder the copy lands in. */
  destination: string;
  /** File-content bytes to copy when the listing knew them, else null. */
  knownBytes: number | null;
}

export type TransferState =
  | { phase: 'idle' }
  | { phase: 'running'; subject: TransferSubject; bytesCopied: number; totalBytes: number }
  | { phase: 'completed'; subject: TransferSubject; bytesCopied: number; skipped: number }
  | { phase: 'canceled'; subject: TransferSubject }
  | { phase: 'failed'; subject: TransferSubject; message: string; mayHaveWritten: boolean };

export interface FileTransferRequest {
  /** The copy to ask for; the hook gives it its id. */
  request: Omit<backend.FileTransferRequest, 'id'>;
  subject: TransferSubject;
}

interface UseFileTransferOptions {
  clusterId: string;
  /** Called once a copy has completed, with what it copied. */
  onCompleted: (subject: TransferSubject) => void;
  /**
   * Called once a copy that may have written something did not complete: it
   * failed, was refused, or was cancelled after it started.
   */
  onInterrupted: (subject: TransferSubject) => void;
}

const MISSING_TAR_MESSAGE =
  'This container has no tar, which copying files needs. Try another container.';

interface CopyApprovals {
  existing: string[];
  unverified: string[];
}

const NOTHING_TO_AGREE: CopyApprovals = { existing: [], unverified: [] };

const errorContext = (clusterId: string) => ({
  action: 'copyFiles',
  source: 'FileCopyModal',
  clusterId,
});

export const useFileTransfer = ({
  clusterId,
  onCompleted,
  onInterrupted,
}: UseFileTransferOptions) => {
  const [state, setState] = useState<TransferState>({ phase: 'idle' });
  const subjectRef = useRef<TransferSubject | null>(null);
  // The id of the copy that was asked for and has not ended. The hook picks
  // it, so the copy can be followed and cancelled before the backend answers.
  const activeIdRef = useRef<string | null>(null);
  const cancelRequestedRef = useRef(false);
  // Coalesce stop requests while they are in flight or acknowledged.
  const stoppedIdRef = useRef<string | null>(null);
  const onCompletedRef = useRef(onCompleted);
  const onInterruptedRef = useRef(onInterrupted);
  useEffect(() => {
    onCompletedRef.current = onCompleted;
    onInterruptedRef.current = onInterrupted;
  }, [onCompleted, onInterrupted]);

  // False once the browser has gone away: a start call that answers after
  // that has no browser left to update.
  const mountedRef = useRef(false);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  // The copy is over, however it ended: nothing is running any more.
  const ended = useCallback((next: TransferState) => {
    activeIdRef.current = null;
    subjectRef.current = null;
    setState(next);
  }, []);

  const applyEvent = useCallback(
    (event: ProgressEvent) => {
      const subject = subjectRef.current;
      if (!subject) {
        return;
      }
      switch (event.status) {
        case backend.FileTransferStatus.FileTransferStatusRunning:
          setState({
            phase: 'running',
            subject,
            bytesCopied: event.bytesCopied,
            totalBytes: event.totalBytes || subject.knownBytes || 0,
          });
          return;
        case backend.FileTransferStatus.FileTransferStatusCompleted:
          ended({
            phase: 'completed',
            subject,
            bytesCopied: event.bytesCopied,
            skipped: event.skipped ?? 0,
          });
          onCompletedRef.current(subject);
          return;
        case backend.FileTransferStatus.FileTransferStatusFailed: {
          const message =
            event.missingTool === 'tar'
              ? MISSING_TAR_MESSAGE
              : errorHandler.handleInline(
                  statusError(event.errorDetails, 'The copy failed.'),
                  errorContext(clusterId)
                ).message;
          ended({ phase: 'failed', subject, message, mayHaveWritten: true });
          onInterruptedRef.current(subject);
          return;
        }
        default:
          ended({ phase: 'canceled', subject });
          onInterruptedRef.current(subject);
      }
    },
    [clusterId, ended]
  );

  useEffect(
    () =>
      onEvent('file-transfer:progress', (event) => {
        if (event && event.id === activeIdRef.current) {
          applyEvent(event);
        }
      }),
    [applyEvent]
  );

  const stop = useCallback((transferId: string) => {
    if (stoppedIdRef.current === transferId) {
      return;
    }
    stoppedIdRef.current = transferId;
    CancelFileTransfer(transferId).catch((error: unknown) => {
      if (activeIdRef.current === transferId) {
        stoppedIdRef.current = null;
        cancelRequestedRef.current = false;
      }
      errorHandler.handleInline(error, { action: 'cancelFileCopy', source: 'FileCopyModal' });
    });
  }, []);

  // Acts on the backend's answer to a start call and returns the names that
  // are still to be agreed, if it started nothing because of them.
  const accept = useCallback(
    (answer: backend.FileTransferStart | null, transferId: string): CopyApprovals => {
      if (activeIdRef.current !== transferId) {
        // A short copy can end, through its events, before this answer.
        return NOTHING_TO_AGREE;
      }
      const existing = answer?.existing ?? [];
      const unverified = answer?.unverified ?? [];
      if (answer?.canceled || existing.length > 0 || unverified.length > 0) {
        ended({ phase: 'idle' });
        // A copy the user cancelled meanwhile has nothing left to ask.
        return cancelRequestedRef.current ? NOTHING_TO_AGREE : { existing, unverified };
      }
      if (!answer?.transfer) {
        throw new Error('The backend did not start the copy.');
      }
      const { totalBytes } = answer.transfer;
      // The backend measured what there is to copy; show it until the first
      // progress event does.
      setState((current) =>
        current.phase === 'running' && current.bytesCopied === 0 && totalBytes > 0
          ? { ...current, totalBytes }
          : current
      );
      return NOTHING_TO_AGREE;
    },
    [ended]
  );

  /**
   * Asks the backend to start a copy. It can ask for approval to overwrite
   * existing entries or entries whose overwrite protection is unverified.
   */
  const start = useCallback(
    async ({ request, subject }: FileTransferRequest): Promise<CopyApprovals> => {
      const transferId = crypto.randomUUID();
      subjectRef.current = subject;
      activeIdRef.current = transferId;
      cancelRequestedRef.current = false;
      setState({
        phase: 'running',
        subject,
        bytesCopied: 0,
        totalBytes: subject.knownBytes ?? 0,
      });
      try {
        return accept(await StartFileTransfer({ ...request, id: transferId }), transferId);
      } catch (error) {
        const details = errorHandler.handleInline(error, errorContext(clusterId));
        if (activeIdRef.current === transferId) {
          ended({ phase: 'failed', subject, message: details.message, mayHaveWritten: false });
          if (mountedRef.current) {
            onInterruptedRef.current(subject);
          }
        }
        return NOTHING_TO_AGREE;
      }
    },
    [accept, clusterId, ended]
  );

  /**
   * Stops the copy, whether it is running or the backend has yet to answer
   * the request for it. Its final event, or that answer, returns the browser
   * to idle.
   */
  const cancel = useCallback(() => {
    const transferId = activeIdRef.current;
    if (transferId) {
      cancelRequestedRef.current = true;
      stop(transferId);
    }
  }, [stop]);

  const dismiss = useCallback(() => {
    setState((current) => (current.phase === 'running' ? current : { phase: 'idle' }));
  }, []);

  // The browser going away cancels its copy: nothing else shows its progress.
  useEffect(() => cancel, [cancel]);

  return { state, start, cancel, dismiss };
};
