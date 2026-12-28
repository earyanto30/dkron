import { DateField, DateFieldProps, useRecordContext } from 'react-admin';

// A date that may not have happened yet, which the API returns as year 1.
export const ZeroDateField: React.FC<DateFieldProps> = (props) => {
    const record = useRecordContext(props);
    if (!record || !(Date.parse(record[props.source]) > 0)) return <span>{props.emptyText ?? '-'}</span>;
    return <DateField {...props} />;
};

export default ZeroDateField;
