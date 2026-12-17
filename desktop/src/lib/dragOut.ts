import { invoke } from "@tauri-apps/api/core";
import { client } from "./api/client";
import { Kind, type HistoryItem } from "./api/gen/unison/local/v1/local_pb";
import { translate } from "./i18n";
import { isLinux, isMac, isWindows } from "./platform";

/** Distance in pixels the pointer travels before a press becomes a drag. */
export const DRAG_THRESHOLD = 4;

/** canDragOut reports whether the system starts a native drag out of the window. */
export function canDragOut(): boolean {
  return isMac() || isWindows() || isLinux();
}

/** canDragItem reports whether the item leaves the window as files. Text has no
 * file content, so it stays in the window. */
export function canDragItem(item: HistoryItem | null | undefined): boolean {
  return !!item?.item && item.item.kind !== Kind.TEXT;
}

/** crossedDragThreshold reports whether the pointer left the press position far
 * enough to start a drag. */
export function crossedDragThreshold(
  start: { x: number; y: number },
  current: { x: number; y: number },
  threshold = DRAG_THRESHOLD,
): boolean {
  return Math.hypot(current.x - start.x, current.y - start.y) >= threshold;
}

/**
 * stageItem writes the content of an item into a fresh staging directory and
 * returns the absolute paths of the copies. The shell keeps the directory, so a
 * terminal inserts a path that still points at the content.
 */
export async function stageItem(item: HistoryItem): Promise<string[]> {
  const info = item.item;
  if (!info) {
    throw new Error(translate("dashboard.dragFailed"));
  }
  const directory = await invoke<string>("drag_staging_dir", { itemId: info.id });
  const response = await client.fetchHistoryItem({ id: info.id, path: directory });
  if (response.files.length === 0) {
    throw new Error(translate("dashboard.dragFailed"));
  }
  return response.files;
}

/** startStagedDrag hands staged files to the native drag of the system. */
export function startStagedDrag(paths: string[]): Promise<void> {
  return invoke("start_file_drag", { paths });
}

/** dragItem stages an item and starts its native drag at once. */
export async function dragItem(item: HistoryItem): Promise<void> {
  const paths = await stageItem(item);
  await startStagedDrag(paths);
}

/** Press that may become a drag. */
interface PendingDrag {
  start: { x: number; y: number };
  item: HistoryItem;
  started: boolean;
  released: boolean;
}

/** DragOut turns the press and move of a pointer into a native drag of the
 * item, so screens do not repeat the gesture. */
export interface DragOut {
  /** pointerDown remembers the press; a plain click opens what the caller
   * renders. */
  pointerDown(event: PointerEvent, item: HistoryItem): void;
  /** pointerMove starts staging once the pointer left the press position, then
   * hands the copies to the native drag. */
  pointerMove(event: PointerEvent): void;
  /** pointerEnd cancels a drag that has not started yet. */
  pointerEnd(): void;
  /** consumeClick reports whether the click ended a drag and must be ignored. */
  consumeClick(event: MouseEvent): boolean;
}

/**
 * createDragOut builds the gesture of one screen. onError receives a staging
 * failure, so the screen can show it in its own notice.
 */
export function createDragOut(onError: (error: unknown) => void): DragOut {
  let pending: PendingDrag | null = null;
  let suppressClick = false;

  return {
    pointerDown(event, item) {
      suppressClick = false;
      pending = null;
      if (!canDragOut() || !canDragItem(item) || event.button !== 0) {
        return;
      }
      const target = event.currentTarget instanceof HTMLElement ? event.currentTarget : null;
      if (target && typeof target.setPointerCapture === "function") {
        target.setPointerCapture(event.pointerId);
      }
      pending = {
        start: { x: event.clientX, y: event.clientY },
        item,
        started: false,
        released: false,
      };
    },

    pointerMove(event) {
      const drag = pending;
      if (!drag || drag.started || drag.released) {
        return;
      }
      if (!crossedDragThreshold(drag.start, { x: event.clientX, y: event.clientY })) {
        return;
      }
      drag.started = true;
      suppressClick = true;
      void stageItem(drag.item).then(
        (paths) => {
          // A release before the copies are ready cancels the drag.
          if (drag.released || pending !== drag) {
            return;
          }
          pending = null;
          void startStagedDrag(paths).catch(onError);
        },
        (error: unknown) => {
          if (pending === drag) {
            pending = null;
          }
          onError(error);
        },
      );
    },

    pointerEnd() {
      if (!pending) {
        return;
      }
      pending.released = true;
      pending = null;
    },

    consumeClick(event) {
      if (suppressClick && event.detail !== 0) {
        suppressClick = false;
        return true;
      }
      suppressClick = false;
      return false;
    },
  };
}

/** DragOutParams are the item and the error handler of the dragOut action. */
export interface DragOutParams {
  item: HistoryItem | null | undefined;
  onError: (error: unknown) => void;
}

/**
 * dragOut is a Svelte action that starts a native drag of the item when the
 * pointer travels far enough. A click that ends a drag is not passed on, so the
 * element keeps its click action for a plain press.
 */
export function dragOut(node: HTMLElement, params: DragOutParams) {
  let current = params;
  const gesture = createDragOut((error: unknown) => current.onError(error));

  function handlePointerDown(event: PointerEvent): void {
    if (current.item) {
      gesture.pointerDown(event, current.item);
    }
  }

  function handlePointerMove(event: PointerEvent): void {
    gesture.pointerMove(event);
  }

  function handlePointerEnd(): void {
    gesture.pointerEnd();
  }

  function handleClick(event: MouseEvent): void {
    if (!gesture.consumeClick(event)) {
      return;
    }
    event.preventDefault();
    event.stopPropagation();
  }

  node.addEventListener("pointerdown", handlePointerDown);
  node.addEventListener("pointermove", handlePointerMove);
  node.addEventListener("pointerup", handlePointerEnd);
  node.addEventListener("pointercancel", handlePointerEnd);
  node.addEventListener("click", handleClick, true);

  return {
    update(next: DragOutParams) {
      current = next;
    },
    destroy() {
      node.removeEventListener("pointerdown", handlePointerDown);
      node.removeEventListener("pointermove", handlePointerMove);
      node.removeEventListener("pointerup", handlePointerEnd);
      node.removeEventListener("pointercancel", handlePointerEnd);
      node.removeEventListener("click", handleClick, true);
    },
  };
}
