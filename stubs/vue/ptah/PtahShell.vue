<!--
  The ptah layout: the sidebar with the menu, the top bar, and the personal menu.
  Published by ptah:install; yours to edit.

  It is a persistent Inertia layout: it stays mounted between pages, and a click in the menu only
  replaces the content. A page of yours uses it like this:

      <script setup lang="ts">
      import PtahShell from '../ptah/PtahShell.vue';
      defineOptions({ layout: PtahShell });
      </script>

  and its handler sends the ptah prop, from ptah.LayoutProps(r), so the menu is there in the first
  frame. Without it the layout asks the API.
-->
<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue';
import { router, usePage } from '@inertiajs/vue3';
import { PtahApi, PtahLayout, setNavigationHandler, setSnapshotScope } from '@ptah-ui/kit/vue';
import type { PtahBoot } from '@ptah-ui/kit/vue';
import '@ptah-ui/kit/ui.css';

/** The ptah prop of a page: ptah.LayoutProps on the server. */
interface PtahShellInfo {
    boot?: PtahBoot | null;
    api?: string;
    brand?: string;
    locale?: string;
    home?: string;
    profile?: string | null;
    logout?: boolean;
    theme_mode?: string | null;
}

const page = usePage<{ ptah?: PtahShellInfo }>();
// The layout stays mounted: only the first page brings the boot data.
const info: PtahShellInfo = page.props.ptah ?? {};
const busy = ref(false);
const api = new PtahApi({ baseUrl: info.api ?? '/ptah/api' });

// The listings kept in the browser belong to this person.
setSnapshotScope(info.boot?.me?.user?.id, info.boot?.me?.company_id);

/** Goes to a URL with Inertia; an answer that is not Inertia becomes a normal page load. */
function visitPtah(url: string): void {
    router.visit(url, {
        onHttpException: () => {
            window.location.assign(url);

            return false;
        },
    });
}

/** The links of the top bar and of the breadcrumbs only replace the content too. */
function followChromeLink(event: MouseEvent): void {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
        return;
    }
    const anchor = (event.target as Element).closest?.('.pl-dropdown a[href], .pl-crumbs a[href]');
    if (!(anchor instanceof HTMLAnchorElement) || (anchor.target && anchor.target !== '_self') || anchor.hasAttribute('download')) {
        return;
    }
    const url = new URL(anchor.href, window.location.href);
    if (url.origin !== window.location.origin || anchor.getAttribute('href')?.startsWith('#')) {
        return;
    }
    event.preventDefault();
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    visitPtah(url.href);
}

let stops: Array<() => void> = [];
onMounted(() => {
    stops = [setNavigationHandler(visitPtah), router.on('start', () => (busy.value = true)), router.on('finish', () => (busy.value = false))];
});
onBeforeUnmount(() => stops.forEach((stop) => stop()));

async function logout(): Promise<void> {
    const answer = await api.logout().catch(() => null);
    // A new document: the session and its CSRF token changed.
    window.location.assign(answer?.redirect ?? '/login');
}

const path = computed(() => new URL(page.url, window.location.origin).pathname);
</script>

<template>
    <div style="display: contents" @click="followChromeLink">
        <PtahLayout
            :api="api"
            :brand="info.brand"
            :locale="info.locale"
            :path="path"
            :on-navigate="visitPtah"
            :profile-url="info.profile ?? undefined"
            :on-logout="info.logout ? logout : undefined"
            :theme-mode-url="info.theme_mode ?? undefined"
            :boot="info.boot ?? null"
            :busy="busy"
        >
            <slot />
        </PtahLayout>
    </div>
</template>
