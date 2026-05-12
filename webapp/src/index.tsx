// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import manifest from 'manifest';
import type {Action, Store} from 'redux';

import type {GlobalState} from '@mattermost/types/store';

import type {PluginRegistry} from 'types/mattermost-webapp';

import {api} from './api/client';
import AttributeManagerPage from './components/attribute_manager_page/attribute_manager_page';
import AttributeOwnersSetting from './components/attribute_owners_setting/attribute_owners_setting';

// Plugin websocket events. The webapp dispatches these to handlers
// after prepending `custom_<plugin-id>_` server-side.
const wsEventOwnerStatusChanged = `custom_${manifest.id}_owner_status_changed`;
const wsEventAccessChanged = `custom_${manifest.id}_access_changed`;

// Product-switcher entry configuration for the attribute owner workspace.
const productBaseURL = '/delegated-attributes';
const productSwitcherIcon = 'account-multiple-outline';
const productSwitcherText = 'Attribute Manager';

// localStorage key used to remember -- across page refreshes -- whether
// the current user previously had access. The product MUST be
// registered synchronously inside `initialize()` for deep links and
// refreshes on `/delegated-attributes` to be matched by the SPA router;
// otherwise Mattermost interprets the path as a team name and redirects
// to /error?type=team_not_found before our async access check resolves.
const accessCacheKey = `${manifest.id}.has_access`;

function readCachedAccess(): boolean {
    try {
        return window.localStorage.getItem(accessCacheKey) === '1';
    } catch {
        return false;
    }
}

function writeCachedAccess(hasAccess: boolean) {
    try {
        window.localStorage.setItem(accessCacheKey, hasAccess ? '1' : '0');
    } catch {
        // Storage is unavailable (private mode, quota, etc.); the
        // worst-case is that the next refresh re-checks via API.
    }
}

export default class Plugin {
    private productID: string | null = null;

    // eslint-disable-next-line @typescript-eslint/no-unused-vars
    public async initialize(registry: PluginRegistry, _store: Store<GlobalState, Action<Record<string, unknown>>>) {
        // System Console picker for who counts as an attribute owner.
        // @see https://developers.mattermost.com/integrate/reference/webapp/webapp-reference/
        registry.registerAdminConsoleCustomSetting(
            'AttributeOwners',
            AttributeOwnersSetting,
            {showTitle: true},
        );

        // Register the product synchronously when the cached access
        // bit says we should. This keeps deep-linking and page refresh
        // working on `/delegated-attributes`. We still validate via
        // /api/v1/me below and unregister if the cache is stale.
        if (readCachedAccess()) {
            this.registerProduct(registry);
        }

        try {
            const me = await api.me();
            const hasAccess = me.is_owner || me.is_delegate;
            writeCachedAccess(hasAccess);
            this.syncProductRegistration(registry, hasAccess);
        } catch {
            // Keep whatever registration state we already have on
            // transient failures; the next refresh / WS event will
            // reconcile.
        }

        // Re-evaluate registration when the calling user gains or
        // loses access without requiring a page reload.
        const handler = async () => {
            try {
                const me = await api.me();
                const hasAccess = me.is_owner || me.is_delegate;
                writeCachedAccess(hasAccess);
                this.syncProductRegistration(registry, hasAccess);
            } catch {
                // Ignore — keep current registration on transient failures.
            }
        };
        registry.registerWebSocketEventHandler(wsEventAccessChanged, handler);
        registry.registerWebSocketEventHandler(wsEventOwnerStatusChanged, handler);
    }

    private registerProduct(registry: PluginRegistry) {
        if (this.productID) {
            return;
        }
        this.productID = registry.registerProduct({
            baseURL: productBaseURL,
            switcherIcon: productSwitcherIcon,
            switcherText: productSwitcherText,
            switcherLinkURL: productBaseURL,
            mainComponent: AttributeManagerPage,
            headerCentreComponent: () => null,
            showTeamSidebar: false,
        });
    }

    private syncProductRegistration(registry: PluginRegistry, hasAccess: boolean) {
        if (hasAccess) {
            this.registerProduct(registry);
        } else if (this.productID) {
            registry.unregisterComponent(this.productID);
            this.productID = null;
        }
    }
}

declare global {
    interface Window {
        registerPlugin(pluginId: string, plugin: Plugin): void;
    }
}

window.registerPlugin(manifest.id, new Plugin());
