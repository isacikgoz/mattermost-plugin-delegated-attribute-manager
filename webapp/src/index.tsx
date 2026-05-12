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

        // Gate the product-switcher entry on owner-or-delegate status.
        try {
            const me = await api.me();
            if (me.is_owner || me.is_delegate) {
                this.registerProduct(registry);
            }
        } catch {
            // Failures here just leave the entry hidden; admins can
            // still reach the System Console picker.
        }

        // Re-evaluate registration when the calling user gains or
        // loses access without requiring a page reload.
        const handler = async () => {
            try {
                const me = await api.me();
                this.syncProductRegistration(registry, me.is_owner || me.is_delegate);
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
