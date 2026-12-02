/**
 * frontend/src/modules/file-copy/useFileTransfer.ts
 *
 * Runs one copy at a time for the Copy Files browser: starts it, follows the
 * backend's progress events, and cancels it when asked or when the browser
 * goes away.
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
  | { phase: 'failed'; subject: TransferSubject; message: string };

export interface FileTransferRequest {
  request: backend.FileTransferRequest;
  subject: TransferSubject;
}

interface UseFileTransferOptions {
  clusterId: string;
  /** Called once a copy has completed, with what it copied. */
  onCompleted: (subject: TransferSubject) => void;
  /** Called once a copy has failed, or was refused, with what it was to copy. */
  onFailed: (subject: TransferSubject) => void;
}

const MISSING_TAR_MESSAGE =
  'This container has no tar, which copying files needs. Try another container.';

const NOTHING_TO_AGREE: string[] = [];

const errorContext = (clusterId: string) => ({
  action: 'copyFiles',
  source: 'FileCopyModal',
  clusterId,
});

export const useFileTransfer = ({ clusterId, onCompleted, onFailed }: UseFileTransferOptions) => {
  const [state, setState] = useState<TransferState>({ phase: 'idle' });
  const subjectRef = useRef<TransferSubject | null>(null);
  // The id of the running copy, once the start call has returned it.
  const activeIdRef = useRef<string | null>(null);
  // True between asking for a copy and learning its id.
  const startingRef = useRef(false);
  // A short copy can end before the start call returns; keep each copy's
  // latest event until the id says which one is ours.
  const earlyEventsRef = useRef(new Map<string, ProgressEvent>());
  const cancelRequestedRef = useRef(false);
  // Each copy is told to stop at most once, however many paths ask.
  const stoppedIdRef = useRef<string | null>(null);
  const onCompletedRef = useRef(onCompleted);
  const onFailedRef = useRef(onFailed);
  useEffect(() => {
    onCompletedRef.current = onCompleted;
    onFailedRef.current = onFailed;
  }, [onCompleted, onFailed]);

  // False once the browser has gone away: a start call that answers after
  // that has no browser left to update.
  const mountedRef = useRef(false);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const applyEvent = useCallback(
    (event: ProgressEvent) => {
      const subject = subjectRef.current;
      if (!subject) {
        return;
      }
      if (event.status === backend.FileTransferStatus.FileTransferStatusRunning) {
        setState({
          phase: 'running',
          subject,
          bytesCopied: event.bytesCopied,
          totalBytes: event.totalBytes || subject.knownBytes || 0,
        });
        return;
      }
      activeIdRef.current = null;
      subjectRef.current = null;
      switch (event.status) {
        case backend.FileTransferStatus.FileTransferStatusCompleted:
          setState({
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
          setState({ phase: 'failed', subject, message });
          onFailedRef.current(subject);
          return;
        }
        default:
          // Cancelled: nothing was kept, so there is nothing to report.
          setState({ phase: 'idle' });
      }
    },
    [clusterId]
  );

  useEffect(
    () =>
      onEvent('file-transfer:progress', (event) => {
        if (!event) {
          return;
        }
        if (startingRef.current) {
          earlyEventsRef.current.set(event.id, event);
          return;
        }
        if (event.id === activeIdRef.current) {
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
      errorHandler.handleInline(error, { action: 'cancelFileCopy', source: 'FileCopyModal' });
    });
  }, []);

  // The copy started: follow it from here, including an end that arrived
  // before its id did.
  const follow = useCallback(
    (transfer: backend.FileTransfer, subject: TransferSubject) => {
      startingRef.current = false;
      activeIdRef.current = transfer.id;
      if (cancelRequestedRef.current) {
        stop(transfer.id);
      }
      const early = earlyEventsRef.current.get(transfer.id);
      earlyEventsRef.current.clear();
      if (early) {
        applyEvent(early);
      } else if (transfer.totalBytes > 0) {
        setState({ phase: 'running', subject, bytesCopied: 0, totalBytes: transfer.totalBytes });
      }
    },
    [applyEvent, stop]
  );

  // The copy did not start, so nothing is running any more.
  const notStarted = useCallback((next: TransferState) => {
    startingRef.current = false;
    subjectRef.current = null;
    setState(next);
  }, []);

  // Acts on the backend's answer to a start call and returns the names that
  // are still to be agreed, if it started nothing because of them.
  const accept = useCallback(
    (answer: backend.FileTransferStart | null, subject: TransferSubject): string[] => {
      const existing = answer?.existing ?? NOTHING_TO_AGREE;
      if (existing.length > 0) {
        notStarted({ phase: 'idle' });
        // A copy the user cancelled meanwhile has nothing left to ask.
        return cancelRequestedRef.current ? NOTHING_TO_AGREE : existing;
      }
      if (!answer?.transfer) {
        throw new Error('The backend did not start the copy.');
      }
      follow(answer.transfer, subject);
      return NOTHING_TO_AGREE;
    },
    [follow, notStarted]
  );

  /**
   * Asks the backend to start a copy. Resolves with the names the destination
   * already has that the request did not agree to replace: nothing was copied
   * and they are to be asked about. Empty when the copy started, or failed.
   */
  const start = useCallback(
    async ({ request, subject }: FileTransferRequest): Promise<string[]> => {
      subjectRef.current = subject;
      startingRef.current = true;
      cancelRequestedRef.current = false;
      earlyEventsRef.current.clear();
      setState({
        phase: 'running',
        subject,
        bytesCopied: 0,
        totalBytes: subject.knownBytes ?? 0,
      });
      try {
        return accept(await StartFileTransfer(request), subject);
      } catch (error) {
        const details = errorHandler.handleInline(error, errorContext(clusterId));
        notStarted({ phase: 'failed', subject, message: details.message });
        if (mountedRef.current) {
          onFailedRef.current(subject);
        }
        return NOTHING_TO_AGREE;
      }
    },
    [accept, clusterId, notStarted]
  );

  /** Stops the running copy; its final event returns the browser to idle. */
  const cancel = useCallback(() => {
    if (activeIdRef.current) {
      stop(activeIdRef.current);
    } else if (startingRef.current) {
      cancelRequestedRef.current = true;
    }
  }, [stop]);

  const dismiss = useCallback(() => {
    setState((current) => (current.phase === 'running' ? current : { phase: 'idle' }));
  }, []);

  // The browser going away cancels its copy: nothing else shows its progress.
  useEffect(() => cancel, [cancel]);

  return { state, start, cancel, dismiss };
};
