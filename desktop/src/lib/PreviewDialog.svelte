<script lang="ts">
  import type { Snippet } from "svelte";
  import type { HistoryItem } from "./api/gen/unison/local/v1/local_pb";
  import { canDragItem, canDragOut, dragOut } from "./dragOut";
  import { t } from "./i18n";

  let {
    ariaLabel,
    closeAriaLabel,
    title,
    onClose,
    children,
    actions,
    dragItem,
    onDragError,
  }: {
    ariaLabel: string;
    closeAriaLabel: string;
    title: string;
    onClose: () => void;
    children: Snippet;
    /** Extra action buttons placed before the Close button. */
    actions?: Snippet;
    /** Item whose content can be dragged out of the preview. */
    dragItem?: HistoryItem | null;
    /** onDragError reports a failed drag out. */
    onDragError?: (error: unknown) => void;
  } = $props();

  const draggable = $derived(canDragItem(dragItem) && canDragOut());

  /** handleKey closes the dialog with Escape. */
  function handleKey(event: KeyboardEvent): void {
    if (event.key !== "Escape") {
      return;
    }
    event.preventDefault();
    onClose();
  }
</script>

<svelte:window onkeydown={handleKey} />

<div class="overlay" role="dialog" aria-modal="true" aria-label={ariaLabel}>
  <button class="backdrop" type="button" aria-label={closeAriaLabel} onclick={onClose}></button>
  <figure>
    <div
      class="content"
      class:draggable
      title={draggable ? t("dashboard.dragHint") : undefined}
      use:dragOut={{ item: dragItem, onError: (error: unknown) => onDragError?.(error) }}
    >
      {@render children()}
    </div>
    <figcaption>
      <span class="preview-title">{title}</span>
      <span class="actions">
        {#if actions}
          {@render actions()}
        {/if}
        <button class="button small" type="button" onclick={onClose}>
          {t("common.close")}
        </button>
      </span>
    </figcaption>
  </figure>
</div>

<style>
  .overlay {
    position: fixed;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 2rem;
    background-color: rgba(0, 0, 0, 0.45);
    z-index: 10;
  }

  .backdrop {
    position: absolute;
    inset: 0;
    border: none;
    background: transparent;
    cursor: zoom-out;
  }

  .overlay figure {
    position: relative;
    display: flex;
    flex-direction: column;
    gap: 0.5rem;
    max-width: 90vw;
    max-height: 90vh;
    margin: 0;
    padding: 0.75rem;
    border-radius: 12px;
    background-color: var(--surface);
  }

  .content {
    display: flex;
    flex-direction: column;
    align-items: center;
    min-width: 0;
    max-width: 100%;
  }

  .content.draggable {
    cursor: grab;
  }

  .overlay :global(canvas) {
    max-width: 100%;
    max-height: 75vh;
    object-fit: contain;
  }

  figcaption {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 1rem;
    color: var(--muted);
    font-size: 0.8125rem;
  }

  .preview-title {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .actions {
    display: flex;
    flex: none;
    gap: 0.35rem;
  }
</style>
