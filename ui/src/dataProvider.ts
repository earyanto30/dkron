import { HttpError, fetchUtils } from 'ra-core';
import jsonServerProvider from 'ra-data-json-server';
import { stringify } from 'query-string';
import { DataProvider } from 'react-admin';

const localApiUrl = `${window.location.protocol}//${window.location.hostname}:8080/v1`;

export const apiUrl = window.DKRON_API_URL || localApiUrl;

const statusHelp: Record<number, string> = {
    400: 'The server could not understand the request.',
    403: "You don't have access to this.",
    404: 'Not found. It may have been deleted.',
    413: 'The request is too big for the server or its proxy.',
    500: 'Dkron had an internal error. Its log has the details.',
    502: "The proxy can't connect to Dkron. Check that it is running.",
    503: 'Dkron is not available now. Try again in a moment.',
    504: 'Dkron took too long to answer.',
};

export const httpClient = (url: String, options: fetchUtils.Options = {}) => {
    if (!options.headers) {
        options.headers = new Headers({ Accept: 'application/json' });
    }

    const token = localStorage.getItem('token');
    if (token) {
        (options.headers as Headers).set('Authorization', `Bearer ${token}`);
    }
    return fetchUtils.fetchJson(url, options).catch(error => {
        // Dkron explains its errors. This is for the others: proxies, the network...
        if (error.name !== 'AbortError' && !error.body?.message) {
            const request = `${options.method || 'GET'} ${new URL(String(url), window.location.href).pathname}`;
            error.message = error.status
                ? `${statusHelp[error.status] || 'The server refused the request.'} (error ${error.status}, ${request})`
                : `Can't reach the Dkron server. Check your connection, and that Dkron is running. (${request})`;
        }
        throw error;
    });
};

const dataProvider = jsonServerProvider(apiUrl, httpClient);

// The API replaces the job if it exists, which someone creating a job doesn't expect.
const checkNewJob = (name: string) =>
    httpClient(`${apiUrl}/jobs/${encodeURIComponent(name)}`).then(
        () => {
            const message = `There is already a job called ${name}, choose another name.`;
            throw new HttpError(message, 409, { message, errors: { name: message } });
        },
        error => {
            if (error.status !== 404) throw error;
        }
    );

const dkronDataProvider: DataProvider = {
    ...dataProvider,
    // The default returns the submitted data, which would keep new passwords in the cache
    create: async (resource: string, params: any) => {
        if (resource === 'jobs') await checkNewJob(params.data.name);
        const { json } = await httpClient(`${apiUrl}/${resource}`, {
            method: 'POST',
            body: JSON.stringify(params.data),
        });
        return { data: json };
    },
    getManyReference: (resource: any, params: any) => {
        const { page, perPage } = params.pagination;
        const { field, order } = params.sort;

        const query = {
            ...fetchUtils.flattenObject(params.filter),
            [params.target]: params.id,
            _sort: field,
            _order: order,
            _start: (page - 1) * perPage,
            _end: page * perPage,
            output_size_limit: 200,
        };
        const url = `${apiUrl}/${params.target}/${params.id}/${resource}?${stringify(query)}`;

        return httpClient(url).then(({ headers, json }) => {
            if (!headers.has('x-total-count')) {
                throw new Error(
                    'The X-Total-Count header is missing in the HTTP Response. The jsonServer Data Provider expects responses for lists of resources to contain this header with the total number of results to build the pagination. If you are using CORS, did you declare X-Total-Count in the Access-Control-Expose-Headers header?'
                );
            }
            return {
                data: json,
                total: parseInt(
                    headers.get('x-total-count')!.split('/').pop() || '',
                    10
                ),
            };
        });
    }
}

export default dkronDataProvider;
