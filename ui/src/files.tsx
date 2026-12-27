import { ReactNode } from 'react';
import FileDownloadIcon from '@mui/icons-material/FileDownload';
import FileUploadIcon from '@mui/icons-material/FileUpload';
import { Button } from '@mui/material';
import { useNotify } from 'react-admin';

export const UploadButton = ({ accept, maxKB, onText, children = 'Upload file' }: {
    accept: string;
    maxKB: number;
    onText: (text: string) => void;
    children?: ReactNode;
}) => {
    const notify = useNotify();
    const read = async (file: File) => {
        if (file.size > maxKB * 1024) {
            notify(`${file.name} is too big, the maximum is ${maxKB} KB`, { type: 'error' });
            return;
        }
        try {
            const text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer());
            if (text.includes('\0')) throw new Error();
            onText(text.replace(/\r\n/g, '\n'));
        } catch {
            notify(`${file.name} is not a text file in UTF-8`, { type: 'error' });
        }
    };
    return (
        <Button component="label" size="small" startIcon={<FileUploadIcon />}>
            {children}
            <input
                type="file"
                hidden
                accept={accept}
                onChange={event => {
                    const file = event.target.files?.[0];
                    // Otherwise choosing the same file again does nothing
                    event.target.value = '';
                    if (file) void read(file);
                }}
            />
        </Button>
    );
};

export const DownloadButton = ({ text, fileName, children = 'Download' }: {
    text: string;
    fileName: string;
    children?: ReactNode;
}) => (
    <Button
        size="small"
        startIcon={<FileDownloadIcon />}
        disabled={!text}
        onClick={() => {
            const url = URL.createObjectURL(new Blob([text], { type: 'text/plain' }));
            const link = document.createElement('a');
            link.href = url;
            link.download = fileName;
            link.click();
            URL.revokeObjectURL(url);
        }}
    >
        {children}
    </Button>
);

// The settings of an executor that are files, and the names to download them.
export const executorFiles = (executor?: string, jobName?: string): Record<string, string> =>
    (executor === 'python' ? { script: `${jobName || 'script'}.py`, requirements: 'requirements.txt' } : {});
