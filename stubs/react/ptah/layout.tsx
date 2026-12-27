// The ptah layout: the sidebar with the menu, the top bar, and the personal menu.
// Published by ptah:install; yours to edit.
//
// It is a persistent Inertia layout: it stays mounted between pages, and a click
// in the menu only replaces the content. A page of yours uses it like this:
//
//     import { ptahLayout } from '../ptah/layout';
//     export default function Reports() { return <h1>Reports</h1>; }
//     Reports.layout = ptahLayout;
//
// and its handler sends the ptah prop, from ptah.LayoutProps(r), so the menu is
// there in the first frame. Without it the layout asks the API.
import { useEffect, useMemo, useState } from 'react';
import type { MouseEvent, ReactNode } from 'react';
import { router, usePage } from '@inertiajs/react';
import { PtahApi, PtahLayout, setNavigationHandler, setSnapshotScope } from '@ptah-ui/kit/react';
import type { PtahBoot } from '@ptah-ui/kit/react';
import '@ptah-ui/kit/ui.css';

/** The ptah prop of a page: ptah.LayoutProps on the server. */
export interface PtahShellInfo {
    boot?: PtahBoot | null;
    api?: string;
    brand?: string;
    locale?: string;
    home?: string;
    profile?: string | null;
    logout?: boolean;
    theme_mode?: string | null;
}

/**
 * Goes to a URL with Inertia, without loading the document again. An answer that
 * is not Inertia (a file, a plain page, an error) becomes a normal page load.
 */
export function visitPtah(url: string): void {
    router.visit(url, {
        onHttpException: () => {
            window.location.assign(url);

            return false;
        },
    });
}

/** The links of the top bar and of the breadcrumbs only replace the content too. */
function followChromeLink(event: MouseEvent<HTMLDivElement>): void {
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
    // The layout stays mounted, so the dropdown has to be closed.
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    visitPtah(url.href);
}

export function PtahShell({ children }: { children: ReactNode }) {
    const page = usePage<{ ptah?: PtahShellInfo }>();
    // The layout stays mounted: only the first page brings the boot data.
    const [info] = useState<PtahShellInfo>(() => page.props.ptah ?? {});
    const [busy, setBusy] = useState(false);
    const api = useMemo(() => new PtahApi({ baseUrl: info.api ?? '/ptah/api' }), [info.api]);

    // The listings kept in the browser belong to this person.
    useState(() => setSnapshotScope(info.boot?.me?.user?.id, info.boot?.me?.company_id));

    useEffect(() => {
        // The links inside the screens go through Inertia too.
        const unhandle = setNavigationHandler(visitPtah);
        const stopStart = router.on('start', () => setBusy(true));
        const stopFinish = router.on('finish', () => setBusy(false));

        return () => {
            unhandle();
            stopStart();
            stopFinish();
        };
    }, []);

    const logout = async () => {
        const answer = await api.logout().catch(() => null);
        // A new document: the session and its CSRF token changed.
        window.location.assign(answer?.redirect ?? '/login');
    };
    const path = new URL(page.url, window.location.origin).pathname;

    return (
        <div style={{ display: 'contents' }} onClick={followChromeLink}>
            <PtahLayout
                api={api}
                brand={info.brand}
                locale={info.locale}
                path={path}
                onNavigate={visitPtah}
                profileUrl={info.profile ?? undefined}
                onLogout={info.logout ? () => void logout() : undefined}
                themeModeUrl={info.theme_mode ?? undefined}
                boot={info.boot ?? null}
                busy={busy}
            >
                {children}
            </PtahLayout>
        </div>
    );
}

/** `Page.layout = ptahLayout` puts a page inside the ptah layout. */
export const ptahLayout = (page: ReactNode) => <PtahShell>{page}</PtahShell>;
