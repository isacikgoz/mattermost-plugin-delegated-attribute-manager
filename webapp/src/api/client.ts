// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import manifest from 'manifest';

export type MeResponse = {
    is_owner: boolean;
    is_delegate: boolean;
    can_create_attributes: boolean;
};

export type UserBrief = {
    user_id: string;
    username: string;
    email?: string;
    first_name?: string;
    last_name?: string;
    nickname?: string;
};

export type AttributeOption = {
    id?: string;
    name: string;
    color?: string;
};

export type AttributeView = {
    field_id: string;
    name: string;
    type: AttributeType;
    options: AttributeOption[];
    access_mode: string;
    visibility: string;
    owner: UserBrief | null;
    delegates: UserBrief[];
    caller_role: 'owner' | 'delegate' | '';
};

export type AttributeType = 'text' | 'select' | 'multiselect' | 'date' | 'user' | 'multiuser';

export type UserValueView = {
    field_id: string;
    name: string;
    type: AttributeType;
    value: unknown;
    caller_role: 'owner' | 'delegate' | '';
};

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

export const api = {
    me: () => request<MeResponse>(`${baseURL}/me`),

    listAttributes: () =>
        request<{attributes: AttributeView[]}>(`${baseURL}/attributes`).then((r) => r.attributes ?? []),

    createAttribute: (input: {name: string; type: AttributeType; options?: AttributeOption[]; access_mode?: string}) =>
        request<AttributeView>(`${baseURL}/attributes`, {
            method: 'POST',
            body: JSON.stringify({access_mode: '', ...input}),
        }),

    updateAttribute: (
        fieldID: string,
        patch: {name?: string; options?: AttributeOption[]; access_mode?: string},
    ) =>
        request<AttributeView>(`${baseURL}/attributes/${encodeURIComponent(fieldID)}`, {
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
        request<{user_id: string; values: UserValueView[]}>(
            `${baseURL}/users/${encodeURIComponent(userID)}/values`,
        ),

    setUserValues: (userID: string, values: Record<string, unknown>) =>
        request<{user_id: string; values: UserValueView[]}>(
            `${baseURL}/users/${encodeURIComponent(userID)}/values`,
            {
                method: 'PATCH',
                body: JSON.stringify({values}),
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
        const res = await fetch(
            `/api/v4/users?page=${page}&per_page=${perPage}&active=true&sort=username`,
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
