<template>
  <main class="launcher-connect">
    <div class="launcher-panel">
      <slot />
    </div>
  </main>
</template>

<style scoped>
.launcher-connect {
  --paper: #fbfaf7;
  --ink: #201f1d;
  --subtle: #67665f;
  --border: #deddd7;
  --accent: #166d5b;
  --tint: #eaf4ef;
  --field: #fff;
  display: grid;
  align-items: center;
  min-height: 100dvh;
  padding: clamp(12px, 4vh, 30px) clamp(14px, 5vw, 30px);
  color: var(--ink);
  background: var(--paper);
  font: 14px/1.55 "Segoe UI", "Microsoft YaHei", sans-serif;
}
:global(.dark .launcher-connect) {
  --paper: #191918;
  --ink: #f4f3f0;
  --subtle: #bcbcb7;
  --border: #444440;
  --accent: #8ae0c6;
  --tint: #1a352e;
  --field: #262625;
}
.launcher-panel { width: min(100%, 406px); min-width: 0; margin-inline: auto; }
.launcher-panel :deep(.input) {
  color: var(--ink);
  background-color: var(--field);
  border: 1px solid var(--border);
  border-radius: 10px;
  min-height: 44px;
  font-size: 15px;
}
.launcher-panel :deep(.input:focus) { outline: 2px solid var(--accent); outline-offset: 1px; box-shadow: none; }
.launcher-panel :deep(.input-label) { color: var(--ink); font-size: 13px; }
.launcher-panel :deep(.btn-primary) {
  width: 100%;
  min-height: 44px;
  border: none;
  color: var(--paper);
  background: var(--ink);
  border-radius: 11px;
  font-weight: 600;
  font-size: 15px;
  box-shadow: none;
}
.launcher-panel :deep(.btn-primary:enabled:hover) { opacity: .88; }
.launcher-panel :deep(.btn-primary:disabled) { opacity: .52; }
.launcher-panel :deep(.connect-title) { color: var(--ink); font-size: clamp(19px, 4vh, 25px); font-weight: 650; }
.launcher-panel :deep(.connect-copy) { color: var(--subtle); font-size: 13px; line-height: 1.6; }
.launcher-panel :deep(.connect-login) { display: grid; gap: clamp(12px, 4vh, 24px); }
.launcher-panel :deep(.connect-login form) { display: grid; gap: clamp(10px, 3vh, 19px); }
@media (max-height: 430px) {
  .launcher-connect { padding-block: 10px; }
  .launcher-panel :deep(.input), .launcher-panel :deep(.btn-primary) { min-height: 36px; padding-block: 7px; }
}
</style>
