// The entry of the frontend: Inertia with Vue. The pages are resources/js/pages/**/*.vue.
import '../css/app.css';
import { createInertiaApp } from '@inertiajs/vue3';
import { createApp, h } from 'vue';

void createInertiaApp({
    serverHead: true,
    progress: {
        color: '#F53003',
    },
    setup({ el, App, props, plugin }) {
        if (!el) {
            return;
        }
        createApp({ render: () => h(App, props) })
            .use(plugin)
            .mount(el);
    },
});
