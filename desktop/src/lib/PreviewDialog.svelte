<script lang="ts">
  import type { Snippet } from "svelte";
  import type { HistoryItem } from "./api/gen/unison/local/v1/local_pb";
  import { canDragItem, canDragOut, dragOut } from "./dragOut";
  import { t } from "./i18n";
  import Icon from "./Icon.svelte";

  let {
    ariaLabel,
    closeAriaLabel,
    title,
    onClose,
    children,
    actions,
    dragItem,
    onDragError,
    position,
    onPrevious,
    onNext,
    previousAriaLabel,
    nextAriaLabel,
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
    /** Place of the previewed item in a gallery, counted from one. */
    position?: { index: number; total: number } | null;
    /** onPrevious shows the item before the previewed one. */
    onPrevious?: () => void;
    /** onNext shows the item after the previewed one. */
    onNext?: () => void;
    previousAriaLabel?: string;
    nextAriaLabel?: string;
  } = $props();

  const draggable = $derived(canDragItem(dragItem) && canDragOut());
  const inGallery = $derived(Boolean(position && position.total > 1));

  /** handleKey closes the dialog with Escape and moves through a gallery with
   * the arrow keys. */
  function handleKey(event: KeyboardEvent): void {
    switch (event.key) {
      case "Escape":
        event.preventDefault();
        onClose();
        return;
      case "ArrowLeft":
        if (!inGallery) {
          return;
        }
        event.preventDefault();
        onPrevious?.();
        return;
      case "ArrowRight":
        if (!inGallery) {
          return;
        }
        event.preventDefault();
        onNext?.();
        return;
    }
  }
</script>

<svelte:window onkeydown={handleKey} />

<div class="overlay" role="dialog" aria-modal="true" aria-label={ariaLabel}>
  <button class="backdrop" type="button" aria-label={closeAriaLabel} onclick={onClose}></button>
  <figure>
    {#if inGallery}
      <button
        class="gallery-nav previous"
        type="button"
        aria-label={previousAriaLabel ?? t("gallery.previous")}
        disabled={!onPrevious}
        onclick={onPrevious}
      >
        <Icon name="chevronLeft" size={20} />
      </button>
      <button
        class="gallery-nav next"
        type="button"
        aria-label={nextAriaLabel ?? t("gallery.next")}
        disabled={!onNext}
        onclick={onNext}
      >
        <Icon name="chevronRight" size={20} />
      </button>
    {/if}
    <div
      class="content"
      class:draggable
      title={draggable ? t("dashboard.dragHint") : undefined}
      use:dragOut={{ item: dragItem, onError: (error: unknown) => onDragError?.(error) }}
    >
      {@render children()}
    </div>
    <figcaption>
      <span class="caption-info">
        <span class="preview-title">{title}</span>
        {#if inGallery}
          <span class="position tabular">{position?.index} / {position?.total}</span>
        {/if}
      </span>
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

  .caption-info {
    display: flex;
    align-items: baseline;
    gap: 0.5rem;
    min-width: 0;
  }

  .position {
    flex: none;
  }

  .gallery-nav {
    position: absolute;
    top: 50%;
    z-index: 1;
    display: flex;
    align-items: center;
    justify-content: center;
    width: 36px;
    height: 36px;
    padding: 0;
    border: 0;
    border-radius: 50%;
    color: var(--text);
    background-color: var(--surface);
    box-shadow: 0 1px 6px rgba(0, 0, 0, 0.25);
    transform: translateY(-50%);
    cursor: default;
  }

  .gallery-nav:hover:not(:disabled) {
    background-color: var(--hover);
  }

  .gallery-nav:disabled {
    opacity: 0.35;
  }

  .gallery-nav.previous {
    left: 0.75rem;
  }

  .gallery-nav.next {
    right: 0.75rem;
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
