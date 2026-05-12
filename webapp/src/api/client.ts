// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import manifest from 'manifest';

import type {
    PropertyFieldOption,
    UserPropertyField,
    UserPropertyFieldPatch,
} from '@mattermost/types/properties';

// Re-export the canonical option type so consumers don't need a second import.
export type AttributeOption = PropertyFieldOption;

// AttributeFieldType is the subset of Mattermost CPA field types
// this plugin manages. The server rejects anything outside this
// allowlist with a 400; the webapp picker only offers these three.
// See server/cpa/field.go::supportedFieldTypes for the canonical
// source of truth.
export type AttributeFieldType = 'text' | 'select' | 'multiselect';

// AttributeAccessMode is the value of `attrs.access_mode` on a CPA
// field. Empty string is the default ("public").
export type AttributeAccessMode = '' | 'source_only' | 'shared_only';

// AttributeVisibility mirrors `model.CustomProfileAttributesVisibility*`.
export type AttributeVisibility = 'always' | 'hidden' | 'when_set';

// AttributeFieldAttrs extends the bundled `UserPropertyField['attrs']`
// with the access control fields (`protected`, `source_plugin_id`,
// `access_mode`) that mattermost-server's CPA layer adds but the
// pinned @mattermost/types build doesn't yet expose.
export type AttributeFieldAttrs = UserPropertyField['attrs'] & {
    protected?: boolean;
    source_plugin_id?: string;
    access_mode?: AttributeAccessMode;
};

// AttributeField is the canonical CPA field shape returned by the
// plugin -- byte-identical to what `model.CPAField` marshals on the
// server, with our access-control attrs typed in.
export type AttributeField = Omit<UserPropertyField, 'type' | 'attrs'> & {
    type: AttributeFieldType;
    attrs: AttributeFieldAttrs;
};

// AttributeFieldPatch is the canonical `PropertyFieldPatch` shape sent
// on PATCH. Type changes after creation are silently ignored by the
// server, but we keep the field for API symmetry with mattermost-server.
export type AttributeFieldPatch = Omit<UserPropertyFieldPatch, 'attrs' | 'type'> & {
    type?: AttributeFieldType;
    attrs?: Partial<AttributeFieldAttrs>;
};

// CallerRole is set on responses from this plugin's API; "" means the
// caller has no access (we filter those out server-side).
export type CallerRole = 'owner' | 'delegate' | '';

export type UserBrief = {
    user_id: string;
    username: string;
    email?: string;
    first_name?: string;
    last_name?: string;
    nickname?: string;
};

// AttributeResponse is the plugin envelope around a canonical
// `AttributeField`: same JSON tree, with delegation metadata layered on.
export type AttributeResponse = AttributeField & {
    owner: UserBrief | null;
    delegates: UserBrief[];
    caller_role: CallerRole;
};

export type MeResponse = {
    is_owner: boolean;
    is_delegate: boolean;
    can_create_attributes: boolean;
};

// UserAttributeValues is the field_id -> raw value map used by both
// GET and PATCH user values endpoints (matches mattermost-server's CPA
// values API exactly).
export type UserAttributeValues = Record<string, unknown>;

export type MattermostUser = {
    id: string;
    username: string;
    email: string;
    first_name?: string;
    last_name?: string;
    nickname?: string;
    delete_at?: number;
};

const baseURL = `/plugins/${manifest.id}/api/v1`;

const defaultHeaders: HeadersInit = {
    'Content-Type': 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
};

async function readError(res: Response): Promise<string> {
    try {
        const body = await res.json();
        if (body && typeof body === 'object') {
            if (typeof (body as {error?: unknown}).error === 'string') {
                return (body as {error: string}).error;
            }
            if (typeof (body as {message?: unknown}).message === 'string') {
                return (body as {message: string}).message;
            }
        }
    } catch {
        // fall through
    }
    return `Request failed with status ${res.status}`;
}

async function request<T>(input: string, init?: RequestInit): Promise<T> {
    const res = await fetch(input, {
        credentials: 'include',
        headers: defaultHeaders,
        ...init,
    });
    if (!res.ok) {
        throw new Error(await readError(res));
    }
    if (res.status === 204) {
        return undefined as unknown as T;
    }
    const text = await res.text();
    if (!text) {
        return undefined as unknown as T;
    }
    return JSON.parse(text) as T;
}

// CreateAttributeInput mirrors the canonical CPAField create body the
// server accepts. We restrict callers to the fields they're allowed to
// set; the server forces `protected`, `source_plugin_id`, and
// `group_id` on top.
export type CreateAttributeInput = {
    name: string;
    type: AttributeFieldType;
    attrs?: {
        access_mode?: AttributeAccessMode;
        visibility?: AttributeVisibility;
        options?: AttributeOption[];
    };
};

export const api = {
    me: () => request<MeResponse>(`${baseURL}/me`),

    listAttributes: () =>
        request<{attributes: AttributeResponse[]}>(`${baseURL}/attributes`).then((r) => r.attributes ?? []),

    createAttribute: (input: CreateAttributeInput) =>
        request<AttributeResponse>(`${baseURL}/attributes`, {
            method: 'POST',
            body: JSON.stringify(input),
        }),

    updateAttribute: (fieldID: string, patch: AttributeFieldPatch) =>
        request<AttributeResponse>(`${baseURL}/attributes/${encodeURIComponent(fieldID)}`, {
            method: 'PATCH',
            body: JSON.stringify(patch),
        }),

    deleteAttribute: (fieldID: string) =>
        request<{status: string}>(`${baseURL}/attributes/${encodeURIComponent(fieldID)}`, {
            method: 'DELETE',
        }),

    addDelegate: (fieldID: string, userID: string) =>
        request<{delegates: UserBrief[]}>(`${baseURL}/attributes/${encodeURIComponent(fieldID)}/delegates`, {
            method: 'POST',
            body: JSON.stringify({user_id: userID}),
        }),

    removeDelegate: (fieldID: string, userID: string) =>
        request<{delegates: UserBrief[]}>(
            `${baseURL}/attributes/${encodeURIComponent(fieldID)}/delegates/${encodeURIComponent(userID)}`,
            {method: 'DELETE'},
        ),

    getUserValues: (userID: string) =>
        request<UserAttributeValues>(
            `${baseURL}/users/${encodeURIComponent(userID)}/values`,
        ),

    setUserValues: (userID: string, values: UserAttributeValues) =>
        request<UserAttributeValues>(
            `${baseURL}/users/${encodeURIComponent(userID)}/values`,
            {
                method: 'PATCH',
                body: JSON.stringify(values),
            },
        ),
};

// Mattermost public APIs the webapp can call directly with the user's
// session. Used for user search / paginated lists in the assignment UI.
export const mattermost = {
    searchUsers: async (term: string, limit = 20): Promise<MattermostUser[]> => {
        const res = await fetch('/api/v4/users/search', {
            method: 'POST',
            credentials: 'include',
            headers: defaultHeaders,
            body: JSON.stringify({term, limit, allow_inactive: false}),
        });
        if (!res.ok) {
            throw new Error(await readError(res));
        }
        const body = await res.json();
        return Array.isArray(body) ? (body as MattermostUser[]) : [];
    },

    listUsers: async (page: number, perPage = 30): Promise<MattermostUser[]> => {
        // Mattermost's `GET /users` only honors `sort` when scoped to a
        // team/channel, so we omit it for the global list. `active=true`
        // hides deactivated accounts; default ordering is by id.
        const res = await fetch(
            `/api/v4/users?page=${page}&per_page=${perPage}&active=true`,
            {credentials: 'include', headers: {'X-Requested-With': 'XMLHttpRequest'}},
        );
        if (!res.ok) {
            throw new Error(await readError(res));
        }
        const body = await res.json();
        return Array.isArray(body) ? (body as MattermostUser[]) : [];
    },

    getUser: async (userID: string): Promise<MattermostUser | null> => {
        const res = await fetch(`/api/v4/users/${encodeURIComponent(userID)}`, {
            credentials: 'include',
            headers: {'X-Requested-With': 'XMLHttpRequest'},
        });
        if (!res.ok) {
            return null;
        }
        return (await res.json()) as MattermostUser;
    },
};

export function userDisplayName(user: {first_name?: string; last_name?: string; nickname?: string; username: string}): string {
    const full = [user.first_name, user.last_name].filter(Boolean).join(' ').trim();
    if (full) {
        return full;
    }
    if (user.nickname) {
        return user.nickname;
    }
    return `@${user.username}`;
}
