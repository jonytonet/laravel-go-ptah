// The dashboard: the widgets of ptah.New().Widgets(...), or the four default cards. Published by ptah:install; yours to edit.
import { PtahDashboard } from '@ptah-ui/kit/react';
import { ptahLayout } from '../../ptah/layout';

export default function Dashboard({ title, locale }: { title?: string; locale?: string }) {
    if (typeof document !== 'undefined' && title) {
        document.title = title;
    }

    return <PtahDashboard locale={locale} />;
}

Dashboard.layout = ptahLayout;
