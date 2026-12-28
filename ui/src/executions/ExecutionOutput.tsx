import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import { Alert, Box, CircularProgress } from '@mui/material';
import { Button, useRecordContext, useRefresh } from 'react-admin';
import FullIcon from '@mui/icons-material/BatteryFull';
import { apiUrl, httpClient } from '../dataProvider';

export const isRunning = (execution: any) => !(Date.parse(execution?.finished_at) > 0);

// The output of an execution, updated every second while it runs.
export const ExecutionOutput = () => {
    const record = useRecordContext();
    const refresh = useRefresh();
    const [loaded, setLoaded] = useState<any>();
    const [error, setError] = useState<string>();
    const box = useRef<HTMLDivElement>(null);
    const atEnd = useRef(true);
    const url = `${apiUrl}/jobs/${record?.job_name}/executions/${record?.id}`;
    // The row can be refreshed first, so only the loaded execution tells when its output is complete
    const live = isRunning(loaded ?? record);

    const load = () =>
        httpClient(url).then(
            ({ json }) => {
                setLoaded(json);
                setError(undefined);
                return json;
            },
            e => setError(`Can't load the output. ${e.message}`)
        );

    useEffect(() => {
        if (!live) return;
        let timer: ReturnType<typeof setTimeout>;
        let closed = false;
        const poll = async () => {
            const execution = await load();
            if (closed) return;
            if (execution && !isRunning(execution)) refresh(); // the row still says that it runs
            else timer = setTimeout(poll, 1000);
        };
        poll();
        return () => {
            closed = true;
            clearTimeout(timer);
        };
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [url, live]);

    const output = (loaded ?? record)?.output;
    // Follow the output, unless the user scrolled up to read
    useLayoutEffect(() => {
        if (live && atEnd.current && box.current) box.current.scrollTop = box.current.scrollHeight;
    }, [output, live]);

    if (!record) return null;
    return (
        <>
            {error && <Alert severity="error" sx={{ mb: 1 }}>{error}</Alert>}
            <Box
                ref={box}
                tabIndex={0}
                onScroll={({ currentTarget: el }) => {
                    atEnd.current = el.scrollHeight - el.scrollTop - el.clientHeight < 30;
                }}
                sx={{
                    p: 2,
                    backgroundColor: '#1a202c',
                    borderRadius: 1,
                    fontFamily: 'monospace',
                    fontSize: '0.875rem',
                    color: '#e2e8f0',
                    whiteSpace: 'pre-wrap',
                    wordBreak: 'break-word',
                    maxHeight: 400,
                    overflow: 'auto',
                }}
            >
                {!live && !loaded && record.output_truncated && (
                    <Box sx={{ mb: 2 }}>
                        <Button label="Load full output" onClick={load} sx={{ color: '#90cdf4' }}>
                            <FullIcon />
                        </Button>
                    </Box>
                )}
                {output || (live ? 'No output yet' : 'Nothing to show')}
                {live && (
                    <Box sx={{ mt: 1, display: 'flex', alignItems: 'center', gap: 1, color: '#90cdf4', fontSize: '0.75rem' }}>
                        <CircularProgress size={12} color="inherit" /> Running, the output updates by itself
                    </Box>
                )}
                <Box sx={{ mt: 2, color: '#a0aec0', fontSize: '0.75rem' }}>
                    Execution {record.id}, group {record.group}
                </Box>
            </Box>
        </>
    );
};
